package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

func (m *tuiModel) appleOverview(width int) string {
	metric := func(value *float64, scale float64, unit string) string {
		if value == nil {
			return "N/A"
		}
		return tuiMetric(optionalMetric{Value: *value, Valid: true}, scale, unit)
	}
	card := func(style lipgloss.Style, label string, lines ...string) string {
		text := style.Render(label) + "\n" + strings.Join(lines, "\n")
		if width < 30 {
			return text + "\n"
		}
		return lipgloss.NewStyle().Border(lipgloss.NormalBorder()).Width(28).Padding(0, 1).Render(text)
	}
	var totals [appleDirections]int64
	if m.apple.Details != nil {
		for _, phase := range m.apple.Details.Phases {
			for _, load := range phase.Directions {
				if load.Direction == appleDirectionNames[appleDownload] {
					totals[appleDownload] += load.PayloadBytes
				} else {
					totals[appleUpload] += load.PayloadBytes
				}
			}
		}
	}
	var cards []string
	for i, enabled := range [appleDirections]bool{m.opts.download, m.opts.upload} {
		if !enabled {
			continue
		}
		style := [appleDirections]lipgloss.Style{m.styles.download, m.styles.upload}[i]
		bps := [appleDirections]*float64{m.apple.DownloadBPS, m.apple.UploadBPS}[i]
		payload := totals[i]
		if m.apple.Provider == "" {
			live := m.appleLoad[i]
			payload = live.payload[i]
			if payload > 0 && live.elapsedMS > 0 {
				bps = new(8000 * float64(payload) / live.elapsedMS)
			}
		}
		cards = append(cards, card(style, directionLabel(appleDirectionNames[i])+" throughput",
			metric(bps, 1e-6, "Mbps"), fmt.Sprintf("%.2f MiB payload", float64(payload)/(1<<20))))
	}
	network := []string{"Idle: " + metric(m.apple.IdleLatencyMS, 1, "ms")}
	if m.opts.download && m.opts.upload && !m.opts.serial {
		network = append(network, "Combined: "+metric(m.apple.RPM, 1, "RPM"))
	} else {
		if m.opts.download {
			network = append(network, "Download: "+metric(m.apple.DownloadRPM, 1, "RPM"))
		}
		if m.opts.upload {
			network = append(network, "Upload: "+metric(m.apple.UploadRPM, 1, "RPM"))
		}
	}
	cards = append(cards, card(m.styles.title, "Latency and estimated RPM", network...))
	if width >= 30*len(cards) {
		return lipgloss.JoinHorizontal(lipgloss.Top, cards...)
	}
	return strings.Join(cards, "\n")
}
