package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

const appleOrigin = "mensura.cdn-apple.com"
const appleConfigURL = "https://" + appleOrigin + "/api/v1/gm/config"
const appleConfigLimit = 64 << 10
const appleProbeLimit = 4 << 10

type appleEndpoints struct {
	small, large, upload *url.URL
	edge                 string
}

func parseAppleConfig(body []byte) (appleEndpoints, error) {
	var wire struct {
		Version int             `json:"version"`
		Edge    json.RawMessage `json:"test_endpoint"`
		URLs    struct {
			Small       string `json:"small_download_url"`
			Large       string `json:"large_download_url"`
			Upload      string `json:"upload_url"`
			SmallHTTPS  string `json:"small_https_download_url"`
			LargeHTTPS  string `json:"large_https_download_url"`
			UploadHTTPS string `json:"https_upload_url"`
		} `json:"urls"`
	}
	var endpoints appleEndpoints
	if err := json.Unmarshal(body, &wire); err != nil || wire.Version != 1 {
		return endpoints, errors.New("invalid Apple v1 configuration")
	}
	if len(wire.Edge) > 0 {
		if err := json.Unmarshal(wire.Edge, &endpoints.edge); err != nil || !validAppleEdge(endpoints.edge) {
			return endpoints, errors.New("invalid Apple test_endpoint")
		}
	}
	for _, field := range []struct {
		name, primary, alias string
		target               **url.URL
	}{
		{"small download", wire.URLs.SmallHTTPS, wire.URLs.Small, &endpoints.small},
		{"large download", wire.URLs.LargeHTTPS, wire.URLs.Large, &endpoints.large},
		{"upload", wire.URLs.UploadHTTPS, wire.URLs.Upload, &endpoints.upload},
	} {
		raw := field.primary
		if raw == "" {
			raw = field.alias
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(raw, "#") ||
			(strings.ToLower(u.Host) != appleOrigin && strings.ToLower(u.Host) != appleOrigin+":443") {
			return endpoints, fmt.Errorf("invalid Apple %s URL", field.name)
		}
		*field.target = u
	}
	return endpoints, nil
}

func validAppleEdge(host string) bool {
	if len(host) > 253 || !strings.HasSuffix(strings.ToLower(host), ".aaplimg.com") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

type appleConn struct {
	http.RoundTripper
	close    func()
	protocol string
}

func (cfg appleRunConfig) dial(ctx context.Context, u *url.URL, edge, protocol string) (appleConn, error) {
	port := u.Port()
	if port == "" {
		port = "443"
	}
	host := u.Hostname()
	if edge != "" {
		host = edge
	}
	address := net.JoinHostPort(host, port)
	if cfg.dialAddress != nil {
		address = cfg.dialAddress(protocol, address)
	}
	tlsConfig := &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: u.Hostname(),
		RootCAs:    cfg.rootCAs,
		NextProtos: []string{protocol},
	}
	if protocol == "h3" {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return appleConn{}, err
		}
		// Resolve under the phase/request context before handing a numeric address to QUIC.
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return appleConn{}, err
		}
		if len(ips) == 0 {
			return appleConn{}, errors.New("no address for HTTP/3 connection")
		}
		quicConfig := &quic.Config{}
		if len(ips) > 1 {
			quicConfig.HandshakeIdleTimeout = 2 * time.Second
		}
		for _, ip := range ips {
			var conn *quic.Conn
			conn, err = quic.DialAddr(ctx, net.JoinHostPort(ip.String(), port), tlsConfig, quicConfig)
			if err == nil {
				h3 := (&http3.Transport{DisableCompression: true}).NewClientConn(conn)
				return appleConn{h3, func() { _ = conn.CloseWithError(0, "") }, protocol}, nil
			}
			if ctx.Err() != nil {
				break
			}
		}
		return appleConn{}, err
	}
	var protocols http.Protocols
	protocols.SetHTTP2(true)
	dialer := tls.Dialer{Config: tlsConfig}
	transport := http.Transport{
		Protocols:          &protocols,
		DisableCompression: true,
		DialTLSContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			if conn.(*tls.Conn).ConnectionState().NegotiatedProtocol != "h2" {
				_ = conn.Close()
				return nil, errors.New("server did not negotiate HTTP/2")
			}
			return conn, nil
		},
	}
	conn, err := transport.NewClientConn(ctx, "https", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return appleConn{}, err
	}
	return appleConn{conn, func() { _ = conn.Close() }, protocol}, nil
}

type appleRequestKind uint8

const (
	appleRequestDefault appleRequestKind = iota
	appleRequestDownload
	appleRequestLiteDownload
	appleRequestProbe
)

func (c appleConn) request(ctx context.Context, method string, u *url.URL, payload io.Reader, size int64, kind appleRequestKind) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), payload)
	if err != nil {
		return nil, errors.New("invalid Apple HTTP request")
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", userAgent)
	if kind == appleRequestLiteDownload {
		req.Header.Set("Range", "bytes=0-9999999")
	}
	if c.protocol == "h3" {
		switch kind {
		case appleRequestDownload, appleRequestLiteDownload:
			// Apple can queue small probes behind a bulk response on the same QUIC connection.
			req.Header.Set("Range", "bytes=0-2097151")
			req.Header.Set("Priority", "u=7, i")
		case appleRequestProbe:
			req.Header.Set("Priority", "u=0")
		}
	}
	if payload != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := c.RoundTrip(req)
	if err != nil {
		return nil, appleNetworkError("request", err)
	}
	if resp.TLS == nil || resp.TLS.NegotiatedProtocol != c.protocol ||
		(c.protocol == "h2" && resp.ProtoMajor != 2) || (c.protocol == "h3" && resp.ProtoMajor != 3) {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("unexpected HTTP protocol, expected %s", c.protocol)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	if kind == appleRequestLiteDownload && (resp.StatusCode != http.StatusPartialContent || resp.ContentLength <= 0 || resp.ContentLength > 10_000_000) {
		_ = resp.Body.Close()
		return nil, errors.New("download did not honor the lite range")
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		_ = resp.Body.Close()
		return nil, errors.New("unexpected HTTP content encoding")
	}
	return resp, nil
}

func appleNetworkError(operation string, err error) error {
	var certificate *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s canceled", operation)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("%s timed out", operation)
	case errors.As(err, &certificate):
		return fmt.Errorf("%s: TLS certificate verification failed", operation)
	default:
		return fmt.Errorf("%s failed", operation)
	}
}

func (cfg appleRunConfig) fetchConfig(ctx context.Context) (appleEndpoints, error) {
	rawURL := cfg.configURL
	if rawURL == "" {
		rawURL = appleConfigURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return appleEndpoints{}, errors.New("invalid config URL")
	}
	conn, err := cfg.dial(ctx, u, "", "h2")
	if err != nil {
		return appleEndpoints{}, appleNetworkError("config HTTP/2 connection", err)
	}
	defer conn.close()
	resp, err := conn.request(ctx, http.MethodGet, u, nil, 0, appleRequestDefault)
	if err != nil {
		return appleEndpoints{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, appleConfigLimit+1))
	if err != nil {
		return appleEndpoints{}, appleNetworkError("config body read", err)
	}
	if len(body) > appleConfigLimit {
		return appleEndpoints{}, errors.New("configuration exceeds size limit")
	}
	return parseAppleConfig(body)
}
