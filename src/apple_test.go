package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

const appleFixtureEdge = "edge.test.aaplimg.com"
const appleFixtureConfig = `{"version":1,"test_endpoint":"` + appleFixtureEdge + `","urls":{
	"small_download_url":"https://` + appleOrigin + `/alias",
	"small_https_download_url":"https://` + appleOrigin + `/small",
	"large_https_download_url":"https://` + appleOrigin + `/large",
	"https_upload_url":"https://` + appleOrigin + `/upload"}}`

func TestAppleConfig(t *testing.T) {
	cfg, err := parseAppleConfig([]byte(appleFixtureConfig))
	if err != nil || cfg.edge != appleFixtureEdge || cfg.small.Path != "/small" || cfg.large.Path != "/large" || cfg.upload.Path != "/upload" {
		t.Fatalf("unexpected config: %+v, %v", cfg, err)
	}
	alias := strings.NewReplacer(`"test_endpoint":"`+appleFixtureEdge+`",`, "", `"small_https_download_url"`, `"ignored"`,
		`"large_https_download_url"`, `"large_download_url"`, `"https_upload_url"`, `"upload_url"`).Replace(appleFixtureConfig)
	cfg, err = parseAppleConfig([]byte(alias))
	if err != nil || cfg.edge != "" || cfg.small.Path != "/alias" {
		t.Fatalf("aliases or optional edge rejected: %+v, %v", cfg, err)
	}
	for _, replacement := range []struct{ original, invalid string }{
		{`"version":1`, `"version":2`},
		{`"version":1`, `"version":"1"`},
		{`"` + appleFixtureEdge + `"`, `null`},
		{appleFixtureEdge, "aaplimg.com"},
		{appleFixtureEdge, "edge.aaplimg.com.evil.test"},
		{appleFixtureEdge, "edge..aaplimg.com"},
		{appleFixtureEdge, "edge-.aaplimg.com"},
		{appleFixtureEdge, "K.aaplimg.com"},
		{appleFixtureEdge, "edge.aaplimg.com:443"},
		{appleFixtureEdge, "127.0.0.1"},
		{"https://" + appleOrigin + "/small", "http://" + appleOrigin + "/small"},
		{appleOrigin + "/small", appleOrigin + ".evil.test/small"},
		{appleOrigin + "/small", "menſura.cdn-apple.com/small"},
		{appleOrigin + "/small", "credential@" + appleOrigin + "/small"},
		{appleOrigin + "/small", appleOrigin + ":8443/small"},
		{appleOrigin + "/small", appleOrigin + ":/small"},
		{appleOrigin + "/small", appleOrigin + "/small#"},
	} {
		if _, err := parseAppleConfig([]byte(strings.Replace(appleFixtureConfig, replacement.original, replacement.invalid, 1))); err == nil {
			t.Errorf("accepted invalid field %q", replacement.invalid)
		}
	}
}

func TestAppleFlagsOffline(t *testing.T) {
	var calls atomic.Int32
	cfg := cliConfig{baseURL: ":", apple: appleRunConfig{dialAddress: func(_, _ string) string {
		calls.Add(1)
		return "127.0.0.1:1"
	}}}
	for _, flag := range []string{"-loaded-latency=false", "-packet-loss=false", "-turn-creds-url=", "-turn-server=", "-metrics-file=", "-protocol=quic", "-download=false"} {
		if got := runCLIContext(context.Background(), []string{"-provider=apple", flag}, io.Discard, io.Discard, cfg); got != 2 {
			t.Errorf("Apple %s exit = %d", flag, got)
		}
	}
	for _, flag := range []string{"--h2", "--h3", "-protocol=h2", "-s=false", "-v=false", "-c=false", "-provider=unknown"} {
		if got := runCLIContext(context.Background(), []string{flag, "-timeout=20ms"}, io.Discard, io.Discard, cfg); got != 2 {
			t.Errorf("Cloudflare %s exit = %d", flag, got)
		}
	}
	for _, flag := range []string{"-help", "-version"} {
		if got := runCLIContext(context.Background(), []string{"-provider=apple", "-protocol=h3", flag}, io.Discard, io.Discard, cfg); got != 0 {
			t.Errorf("Apple %s exit = %d", flag, got)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("offline commands dialed %d times", calls.Load())
	}
}

func appleFixture(t *testing.T, h2, h3 bool, handler http.HandlerFunc) appleRunConfig {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	identity := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{appleOrigin},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, identity, identity, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tlsConfig := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	checkedHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != appleOrigin || r.TLS == nil || r.TLS.ServerName != appleOrigin || (r.ProtoMajor != 2 && r.ProtoMajor != 3) {
			t.Errorf("unexpected protocol or authority: %s %s %+v", r.Proto, r.Host, r.TLS)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("Apple request included credentials")
		}
		if got := r.UserAgent(); got != "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36" {
			t.Errorf("unexpected Apple User-Agent: %q", got)
		}
		handler(w, r)
	})
	server := httptest.NewUnstartedServer(checkedHandler)
	server.EnableHTTP2 = h2
	server.TLS = tlsConfig.Clone()
	server.Config.HTTP2 = &http.HTTP2Config{MaxReceiveBufferPerStream: 64 << 10}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)

	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udp.Close() })
	if h3 {
		server := &http3.Server{
			TLSConfig: tlsConfig, Handler: checkedHandler,
			QUICConfig: &quic.Config{InitialStreamReceiveWindow: 64 << 10, MaxStreamReceiveWindow: 64 << 10},
		}
		served := make(chan error, 1)
		go func() { served <- server.Serve(udp) }()
		t.Cleanup(func() {
			_ = server.Close()
			if err := <-served; !errors.Is(err, http.ErrServerClosed) {
				t.Errorf("HTTP/3 fixture: %v", err)
			}
		})
	}
	var dials atomic.Int32
	return appleRunConfig{
		rootCAs: roots, phaseDuration: 2200 * time.Millisecond,
		downloadCap: 32 << 20, uploadCap: 64 << 20,
		dialAddress: func(protocol, address string) string {
			want := appleFixtureEdge + ":443"
			if dials.Add(1) == 1 {
				want = appleOrigin + ":443"
			}
			if address != want {
				t.Errorf("unexpected dial address %q", address)
			}
			if protocol == "h3" {
				return udp.LocalAddr().String()
			}
			return server.Listener.Addr().String()
		},
	}
}

func appleTestRun(t *testing.T, ctx context.Context, cfg appleRunConfig, args ...string) (appleResult, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	args = append([]string{"-provider=apple", "-c", "-v"}, args...)
	code := runCLIContext(ctx, args, &stdout, &stderr, cliConfig{apple: cfg})
	var result appleResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("exit=%d, invalid JSON %q: %v (%s)", code, stdout.String(), err, stderr.String())
	}
	return result, stderr.String(), code
}

func TestAppleCLIParallelAndSerial(t *testing.T) {
	for _, serial := range []bool{false, true} {
		name := "h2_parallel"
		if serial {
			name = "h3_serial"
		}
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			connections := map[string]map[string]bool{"/large": {}, "/upload": {}}
			active := make(map[string]*http.Request)
			var warmDown, warmUp, coldLoaded, idle, overlap int
			var configCalls int
			chunk := make([]byte, 32<<10)
			cfg := appleFixture(t, true, serial, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/gm/config" {
					if r.ProtoMajor != 2 {
						t.Error("config did not use HTTP/2")
					}
					mu.Lock()
					configCalls++
					mu.Unlock()
					_, _ = io.WriteString(w, appleFixtureConfig)
					return
				}
				if (r.ProtoMajor == 3) != serial {
					t.Errorf("wrong measurement protocol: %s", r.Proto)
				}
				mu.Lock()
				if r.URL.Path == "/small" {
					down, up := false, false
					for _, load := range active {
						if load.Context().Err() == nil {
							down = down || load.URL.Path == "/large"
							up = up || load.URL.Path == "/upload"
						}
					}
					if down && up {
						overlap++
					}
					switch load := active[r.RemoteAddr]; {
					case load != nil && load.URL.Path == "/large":
						warmDown++
					case load != nil && load.URL.Path == "/upload":
						warmUp++
					case down || up:
						coldLoaded++
					default:
						idle++
					}
					mu.Unlock()
					_, _ = io.WriteString(w, "a")
					return
				}
				if connections[r.URL.Path] == nil || r.URL.Path == "/upload" && (r.Method != "POST" || r.ContentLength <= 0 || r.ContentLength > applePostSize) || r.URL.Path == "/large" && r.Method != "GET" {
					mu.Unlock()
					t.Errorf("unexpected load request %s %s (%d bytes)", r.Method, r.URL.Path, r.ContentLength)
					http.Error(w, "bad request", 400)
					return
				}
				connections[r.URL.Path][r.RemoteAddr] = true
				active[r.RemoteAddr] = r
				mu.Unlock()
				defer func() {
					mu.Lock()
					delete(active, r.RemoteAddr)
					mu.Unlock()
				}()
				if r.URL.Path == "/large" {
					for r.Context().Err() == nil {
						if _, err := w.Write(chunk); err != nil || http.NewResponseController(w).Flush() != nil || !waitContext(r.Context(), 10*time.Millisecond) {
							return
						}
					}
					return
				}
				var buf [32 << 10]byte
				for {
					_, err := io.ReadFull(r.Body, buf[:])
					if err == io.EOF {
						w.WriteHeader(http.StatusOK)
						return
					}
					if err != nil || !waitContext(r.Context(), 10*time.Millisecond) {
						return
					}
				}
			})
			args := []string{"--h2"}
			if serial {
				args = []string{"-s", "--h3"}
			}
			result, diagnostics, code := appleTestRun(t, context.Background(), cfg, args...)
			if code != 0 || result.Provider != "apple" || result.DownloadBPS == nil || *result.DownloadBPS <= 0 || result.UploadBPS == nil || *result.UploadBPS <= 0 || result.IdleLatencyMS == nil || result.Details == nil || result.Details.IdleSamples != appleIdleProbes {
				t.Fatalf("incomplete measurement: exit=%d result=%+v details=%+v stderr=%s", code, result, result.Details, diagnostics)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(connections["/large"]) != 4 || len(connections["/upload"]) != 4 || configCalls != 1 || idle != appleIdleProbes || coldLoaded < 2 || warmDown < 2 {
				t.Fatalf("connections=%v, config=%d, idle=%d, cold=%d, warm download=%d", connections, configCalls, idle, coldLoaded, warmDown)
			}
			if serial {
				if result.Mode != "serial" || result.Protocol != "h3" || result.RPM != nil || result.DownloadRPM == nil || result.UploadRPM == nil || len(result.Details.Phases) != 2 || warmUp < 2 || overlap != 0 {
					t.Fatalf("wrong serial result: %+v, phases=%+v, warm upload=%d, overlap=%d", result, result.Details.Phases, warmUp, overlap)
				}
			} else if result.Mode != "parallel" || result.Protocol != "h2" || result.RPM == nil || result.DownloadRPM != nil || result.UploadRPM != nil || len(result.Details.Phases) != 1 || overlap < 2 {
				t.Fatalf("wrong parallel result: %+v, overlap=%d", result, overlap)
			}
		})
	}
}

func TestAppleCLITransportFailures(t *testing.T) {
	for _, kind := range []string{"certificate", "redirect", "oversize", "no-h2", "no-h3"} {
		t.Run(kind, func(t *testing.T) {
			var config, measurement atomic.Int32
			cfg := appleFixture(t, kind != "no-h2", false, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/gm/config" {
					measurement.Add(1)
					return
				}
				config.Add(1)
				switch kind {
				case "redirect":
					http.Redirect(w, r, "/small", http.StatusFound)
				case "oversize":
					_, _ = io.WriteString(w, strings.Repeat("x", appleConfigLimit+1))
				default:
					_, _ = io.WriteString(w, appleFixtureConfig)
				}
			})
			cfg.phaseDuration = 150 * time.Millisecond
			args := []string{"-download", "-timeout=75ms"}
			if kind == "certificate" {
				cfg.rootCAs = x509.NewCertPool()
			}
			if kind == "no-h3" {
				args = append(args, "-protocol=h3")
			}
			result, stderr, code := appleTestRun(t, context.Background(), cfg, args...)
			if code != 1 || stderr == "" || result.DownloadBPS != nil || result.IdleLatencyMS != nil || measurement.Load() != 0 {
				t.Fatalf("accepted unavailable transport: exit=%d, result=%+v, stderr=%s", code, result, stderr)
			}
			if (kind == "certificate" || kind == "no-h2") && config.Load() != 0 {
				t.Fatal("configuration request reached server without trusted HTTP/2")
			}
			if strings.Contains(stderr, appleFixtureEdge) || strings.Contains(stderr, "127.0.0.1") {
				t.Fatalf("diagnostics leaked dial destination: %s", stderr)
			}
		})
	}
}

func TestAppleCLICapsAndUploadAcknowledgment(t *testing.T) {
	for _, kind := range []string{"download", "upload", "upload rejected", "upload early 2xx"} {
		t.Run(kind, func(t *testing.T) {
			var other atomic.Int32
			var received atomic.Int64
			cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/gm/config":
					_, _ = io.WriteString(w, appleFixtureConfig)
				case "/small":
					_, _ = io.WriteString(w, "a")
				case "/large":
					if kind != "download" {
						other.Add(1)
					}
					_, _ = w.Write(make([]byte, 128<<10))
				case "/upload":
					if kind == "download" {
						other.Add(1)
					}
					if kind == "upload early 2xx" {
						w.WriteHeader(http.StatusOK)
						return
					}
					n, _ := io.Copy(io.Discard, r.Body)
					received.Add(n)
					if kind == "upload rejected" {
						w.WriteHeader(http.StatusBadRequest)
					}
				}
			})
			cfg.downloadCap = 33<<10 + 1
			cfg.uploadCap = applePostSize + 1<<20
			flag := "-upload"
			if kind == "download" {
				flag = "-download"
			}
			result, stderr, code := appleTestRun(t, context.Background(), cfg, flag)
			if code != 1 || result.RPM != nil || result.DownloadRPM != nil || result.UploadRPM != nil || result.IdleLatencyMS == nil || other.Load() != 0 || len(result.Details.Phases) != 1 {
				t.Fatalf("expected partial single-direction measurement: exit=%d result=%+v stderr=%s", code, result, stderr)
			}
			phase := result.Details.Phases[0]
			load := phase.Directions[0]
			switch kind {
			case "download":
				if result.DownloadBPS == nil || result.UploadBPS != nil || load.PayloadBytes != cfg.downloadCap || load.ScheduledBytes != 0 {
					t.Fatalf("download cap not enforced: %+v", load)
				}
			case "upload":
				if result.DownloadBPS != nil || result.UploadBPS == nil || load.PayloadBytes != cfg.uploadCap || load.ScheduledBytes != cfg.uploadCap || received.Load() != cfg.uploadCap {
					t.Fatalf("upload cap or acknowledgment incorrect: %+v, wire bytes=%d", load, received.Load())
				}
			default:
				if result.UploadBPS != nil || load.PayloadBytes != 0 || load.ScheduledBytes <= 0 || load.ScheduledBytes > cfg.uploadCap || received.Load() > load.ScheduledBytes {
					t.Fatalf("failed upload was counted or exceeded cap: %+v, wire bytes=%d", load, received.Load())
				}
			}
		})
	}
}

func TestAppleSlowUpload(t *testing.T) {
	cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gm/config":
			_, _ = io.WriteString(w, appleFixtureConfig)
		case "/small":
			_, _ = io.WriteString(w, "a")
		case "/upload":
			buf := make([]byte, 16<<10)
			for {
				if _, err := r.Body.Read(buf); err != nil {
					if !errors.Is(err, io.EOF) {
						w.WriteHeader(http.StatusBadRequest)
					}
					return
				}
				if !waitContext(r.Context(), 20*time.Millisecond) {
					return
				}
			}
		}
	})
	result, stderr, code := appleTestRun(t, context.Background(), cfg, "-upload")
	if result.UploadBPS == nil || len(result.Details.Phases) != 1 || result.Details.Phases[0].Directions[0].PayloadBytes < appleInitialPostSize {
		t.Fatalf("slow upload did not acknowledge a result: exit=%d stderr=%s", code, stderr)
	}
}

func TestAppleStreamingDownloadContinuesAfterRequestDeadline(t *testing.T) {
	var requests atomic.Int32
	cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gm/config":
			_, _ = io.WriteString(w, appleFixtureConfig)
		case "/small":
			_, _ = io.WriteString(w, "a")
		case "/large":
			requests.Add(1)
			for r.Context().Err() == nil {
				if _, err := io.WriteString(w, "data"); err != nil {
					return
				}
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
				_ = waitContext(r.Context(), 20*time.Millisecond)
			}
		}
	})
	cfg.phaseDuration = 900 * time.Millisecond
	result, stderr, code := appleTestRun(t, context.Background(), cfg, "-download", "-timeout=300ms")
	if result.DownloadBPS == nil || requests.Load() <= appleConnections || strings.Contains(stderr, "download body read timed out") {
		t.Fatalf("download did not continue until the phase deadline: exit=%d, requests=%d, stderr=%s", code, requests.Load(), stderr)
	}
}

func TestAppleSlowLoadedProbes(t *testing.T) {
	var active atomic.Int32
	cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gm/config":
			_, _ = io.WriteString(w, appleFixtureConfig)
		case "/small":
			if active.Load() != 0 && !waitContext(r.Context(), 1100*time.Millisecond) {
				return
			}
			_, _ = io.WriteString(w, "a")
		case "/large":
			active.Add(1)
			defer active.Add(-1)
			for r.Context().Err() == nil {
				if _, err := io.WriteString(w, "data"); err != nil {
					return
				}
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
				_ = waitContext(r.Context(), 20*time.Millisecond)
			}
		}
	})
	cfg.phaseDuration = 3500 * time.Millisecond
	result, stderr, code := appleTestRun(t, context.Background(), cfg, "-download")
	if code != 0 || result.DownloadRPM == nil || *result.DownloadRPM >= 60 {
		t.Fatalf("slow loaded probes should count: exit=%d result=%+v stderr=%s", code, result, stderr)
	}
}

func TestAppleCLIParallelRequiresTransferOverlap(t *testing.T) {
	var received atomic.Int64
	cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gm/config":
			_, _ = io.WriteString(w, appleFixtureConfig)
		case "/small":
			_, _ = io.WriteString(w, "a")
		case "/large":
			for r.Context().Err() == nil {
				if _, err := io.WriteString(w, "data"); err != nil || http.NewResponseController(w).Flush() != nil || !waitContext(r.Context(), 10*time.Millisecond) {
					return
				}
			}
		case "/upload":
			n, _ := io.Copy(io.Discard, r.Body)
			received.Add(n)
			// Keep the HTTP request open after its upload has finished.
			<-r.Context().Done()
		}
	})
	cfg.phaseDuration = 850 * time.Millisecond
	cfg.uploadCap = 32 << 10
	var stdout, stderr bytes.Buffer
	code := runCLIContext(context.Background(), []string{"-provider=apple", "-v"}, &stdout, &stderr, cliConfig{apple: cfg})
	if code != 1 || received.Load() != cfg.uploadCap || !strings.Contains(stdout.String(), "Upload throughput: N/A") ||
		!strings.Contains(stdout.String(), "Approximate responsiveness: N/A") || !strings.Contains(stdout.String(), "0 paired probes") ||
		!strings.Contains(stdout.String(), "Protocol: h2 | Mode: parallel | Idle probes: 5/5") ||
		strings.Contains(stdout.String(), "Download throughput: N/A") || strings.ContainsAny(stdout.String()+stderr.String(), "\r\033") {
		t.Fatalf("exit=%d, received=%d, stdout=%s, stderr=%s", code, received.Load(), stdout.String(), stderr.String())
	}
}

func TestAppleCLICancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	var once sync.Once
	cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/gm/config":
			_, _ = io.WriteString(w, appleFixtureConfig)
		case "/small":
			_, _ = io.WriteString(w, "a")
		case "/large":
			once.Do(func() {
				close(started)
				<-r.Context().Done()
				close(stopped)
			})
		}
	})
	go func() {
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
	}()
	result, _, code := appleTestRun(t, ctx, cfg, "-download")
	if code != 130 || result.IdleLatencyMS == nil || result.DownloadRPM != nil {
		t.Fatalf("cancellation exit=%d result=%+v", code, result)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("load request did not stop")
	}
}

func TestAppleRPM(t *testing.T) {
	if value := appleRPM([][2]float64{{1, 2}}); value != 0 {
		t.Fatalf("one pair yielded %f RPM", value)
	}
	pairs := make([][2]float64, 20)
	for i := range pairs {
		pairs[i] = [2]float64{10, 30}
	}
	pairs[0][0] = 900
	pairs[1][1] = 400
	if value := appleRPM(pairs); value != 4000 {
		t.Fatalf("expected 4000 RPM after independent trimming, got %f", value)
	}
}

func TestAppleLiteDownloadRange(t *testing.T) {
	for _, flags := range [][]string{{"-lite"}, {"-download", "-upload", "-lite-download"}} {
		var download, upload atomic.Int32
		cfg := appleFixture(t, true, false, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/gm/config":
				_, _ = io.WriteString(w, appleFixtureConfig)
			case "/small":
				_, _ = io.WriteString(w, "a")
			case "/large":
				download.Add(1)
				if got := r.Header.Get("Range"); got != "bytes=0-9999999" {
					t.Errorf("unexpected download range %q", got)
				}
				w.Header().Set("Content-Length", "128")
				w.Header().Set("Content-Range", "bytes 0-127/128")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, strings.Repeat("a", 128))
			case "/upload":
				upload.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
			}
		})
		cfg.phaseDuration = 200 * time.Millisecond
		result, stderr, code := appleTestRun(t, t.Context(), cfg, append(flags, "--apple")...)
		if result.DownloadBPS == nil || download.Load() == 0 || upload.Load() == 0 {
			t.Fatalf("lite %v did not run both directions: exit=%d stderr=%s", flags, code, stderr)
		}
	}
}

func TestAppleMbpsPresentation(t *testing.T) {
	var stdout bytes.Buffer
	result := appleResult{DownloadBPS: new(46990385.59)}
	result.printMetrics(cliOptions{download: true}, &stdout)
	if !strings.Contains(stdout.String(), "46.99 Mbps") {
		t.Fatalf("unexpected throughput: %s", stdout.String())
	}
}
