package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const applePhaseDuration = 20 * time.Second
const appleDownloadCap = 512 << 20
const appleUploadCap = 256 << 20
const appleIdleProbes = 5

// Private fixture routing and per-run limits. Zero limits select production defaults.
type appleRunConfig struct {
	configURL     string
	rootCAs       *x509.CertPool
	dialAddress   func(protocol, address string) string
	phaseDuration time.Duration
	downloadCap   int64
	uploadCap     int64
}

type appleResult struct {
	Provider      string        `json:"provider"`
	Protocol      string        `json:"protocol"`
	Mode          string        `json:"mode"`
	DownloadBPS   *float64      `json:"download_bps,omitempty"`
	UploadBPS     *float64      `json:"upload_bps,omitempty"`
	IdleLatencyMS *float64      `json:"idle_latency_ms,omitempty"`
	RPM           *float64      `json:"rpm,omitempty"`
	DownloadRPM   *float64      `json:"download_rpm,omitempty"`
	UploadRPM     *float64      `json:"upload_rpm,omitempty"`
	Details       *appleDetails `json:"details,omitempty"`
}

type appleDetails struct {
	IdleSamples int                 `json:"idle_samples"`
	Phases      []applePhaseDetails `json:"phases,omitempty"`
}

type applePhaseDetails struct {
	ElapsedMS  float64            `json:"elapsed_ms"`
	ProbePairs int                `json:"probe_pairs"`
	Directions []appleLoadDetails `json:"directions"`
}

type appleLoadDetails struct {
	Direction      string `json:"direction"`
	PayloadBytes   int64  `json:"payload_bytes"`
	ScheduledBytes int64  `json:"scheduled_bytes,omitempty"`
	Transfers      int    `json:"completed_transfers"`
}

func runApple(ctx context.Context, opts cliOptions, stdout, stderr io.Writer, cfg appleRunConfig, observe func(any)) int {
	if cfg.phaseDuration <= 0 || cfg.phaseDuration > applePhaseDuration {
		cfg.phaseDuration = applePhaseDuration
	}
	if cfg.downloadCap <= 0 || cfg.downloadCap > appleDownloadCap {
		cfg.downloadCap = appleDownloadCap
	}
	if cfg.uploadCap <= 0 || cfg.uploadCap > appleUploadCap {
		cfg.uploadCap = appleUploadCap
	}
	result := appleResult{Provider: "apple", Protocol: opts.protocol, Mode: "parallel"}
	if opts.serial {
		result.Mode = "serial"
	}
	if opts.verbose || observe != nil {
		result.Details = &appleDetails{}
	}
	failed := measureApple(ctx, opts, cfg, stderr, &result, observe)
	if observe != nil {
		observe(tuiAppleResultMsg(result))
	}
	if !opts.verbose {
		result.Details = nil
	}
	if opts.compact {
		if err := json.NewEncoder(stdout).Encode(result); err != nil {
			_, _ = fmt.Fprintln(stderr, "Error: could not write Apple JSON result")
			failed = true
		}
	} else {
		result.print(opts, stdout)
	}
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(stderr, "Warning: Apple measurement canceled")
		return 130
	}
	if failed {
		return 1
	}
	return 0
}

func measureApple(ctx context.Context, opts cliOptions, cfg appleRunConfig, stderr io.Writer, result *appleResult, observe func(any)) bool {
	selections := [][appleDirections]bool{{opts.download, opts.upload}}
	if opts.serial && opts.download && opts.upload {
		selections = [][appleDirections]bool{{true, false}, {false, true}}
	}
	progress := func(done int, label string) {
		if observe != nil {
			observe(tuiProgressMsg{Done: done, Total: len(selections) + 2, Label: label})
		}
	}
	progress(0, "Fetching Apple configuration")
	configCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	urls, err := cfg.fetchConfig(configCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			_, _ = fmt.Fprintf(stderr, "Error: Apple configuration: %v\n", err)
		}
		return true
	}

	progress(1, "Measuring idle latency")
	var idle []float64
	var idleErr error
	for i := 0; i < appleIdleProbes && ctx.Err() == nil; i++ {
		probeCtx, cancel := context.WithTimeout(ctx, opts.timeout)
		ms, err := cfg.smallProbe(probeCtx, urls, opts.protocol, false)
		cancel()
		if err == nil {
			idle = append(idle, ms)
		} else {
			idleErr = err
		}
	}
	failed := len(idle) == 0
	if !failed {
		result.IdleLatencyMS = new(median(idle))
	} else if ctx.Err() == nil {
		_, _ = fmt.Fprintf(stderr, "Warning: Apple idle latency unavailable: %v\n", idleErr)
	}
	if result.Details != nil {
		result.Details.IdleSamples = len(idle)
	}

	for i, selected := range selections {
		if ctx.Err() != nil {
			break
		}
		label := "Measuring download and upload"
		if !selected[appleUpload] {
			label = "Measuring download"
		} else if !selected[appleDownload] {
			label = "Measuring upload"
		}
		progress(i+2, label)
		phase, failures, rpm := runApplePhase(ctx, opts, cfg, urls, selected, observe)
		if result.Details != nil {
			result.Details.Phases = append(result.Details.Phases, phase)
		}
		speeds := [appleDirections]**float64{&result.DownloadBPS, &result.UploadBPS}
		for _, load := range phase.Directions {
			direction := appleDownload
			if load.Direction == appleDirectionNames[appleUpload] {
				direction = appleUpload
			}
			if load.PayloadBytes > 0 && phase.ElapsedMS > 0 {
				*speeds[direction] = new(8000 * float64(load.PayloadBytes) / phase.ElapsedMS)
			} else if ctx.Err() == nil && failures[direction] == nil {
				_, _ = fmt.Fprintf(stderr, "Warning: Apple %s throughput unavailable\n", load.Direction)
			}
			if failures[direction] != nil {
				_, _ = fmt.Fprintf(stderr, "Warning: Apple %s measurement: %v\n", load.Direction, failures[direction])
			}
			failed = failed || *speeds[direction] == nil || failures[direction] != nil
		}
		if rpm == 0 {
			if ctx.Err() == nil {
				_, _ = fmt.Fprintln(stderr, "Warning: Apple approximate RPM unavailable (fewer than two eligible probe pairs)")
			}
			failed = true
			continue
		}
		switch {
		case selected[appleDownload] && selected[appleUpload]:
			result.RPM = &rpm
		case selected[appleDownload]:
			result.DownloadRPM = &rpm
		case selected[appleUpload]:
			result.UploadRPM = &rpm
		}
	}
	return failed
}

func (r appleResult) print(opts cliOptions, stdout io.Writer) {
	_, _ = fmt.Fprintln(stdout, "Apple Network Quality")
	r.printMetrics(opts, stdout)
	if r.Details != nil {
		r.printDetails(stdout)
	}
}

func (r appleResult) printMetrics(opts cliOptions, stdout io.Writer) {
	ui := textUI{stdout: stdout}
	metric := func(label string, value *float64, scale float64, unit string) {
		if value == nil {
			ui.metric(label, 0, false, unit)
		} else {
			ui.metric(label, *value*scale, true, unit)
		}
	}
	metric("Idle latency", r.IdleLatencyMS, 1, "ms")
	if opts.download {
		metric("Download throughput", r.DownloadBPS, 1e-6, "Mbps")
	}
	if opts.upload {
		metric("Upload throughput", r.UploadBPS, 1e-6, "Mbps")
	}
	if opts.download && opts.upload && !opts.serial {
		metric("Approximate responsiveness", r.RPM, 1, "RPM")
	} else {
		if opts.download {
			metric("Download approximate responsiveness", r.DownloadRPM, 1, "RPM")
		}
		if opts.upload {
			metric("Upload approximate responsiveness", r.UploadRPM, 1, "RPM")
		}
	}
}

func (r appleResult) printDetails(stdout io.Writer) {
	_, _ = fmt.Fprintf(stdout, "Protocol: %s | Mode: %s | Idle probes: %d/%d\n", r.Protocol, r.Mode, r.Details.IdleSamples, appleIdleProbes)
	for _, phase := range r.Details.Phases {
		_, _ = fmt.Fprintf(stdout, "Load phase: %.2f ms, %d paired probes\n", phase.ElapsedMS, phase.ProbePairs)
		for _, load := range phase.Directions {
			_, _ = fmt.Fprintf(stdout, "  %s: %d bytes, %d completed transfers\n", directionLabel(load.Direction), load.PayloadBytes, load.Transfers)
		}
	}
}
