package dlna

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GetProtocolInfo asks one renderer what it will accept.
//
// The answer arrives as a comma-separated list of source sinks and is the only place the
// device itself states its formats, so an approved renderer's capability row comes from here
// rather than from a model-name lookup table that goes stale the moment the device is
// updated. ConnectionManager is where the spec puts the action; a description that omitted
// it is asked over AVTransport, which some bridges answer anyway.
func (r Renderer) GetProtocolInfo(ctx context.Context, client *http.Client) (Capabilities, error) {
	url := r.ConnectionManagerURL
	if url == "" {
		url = r.AVTransportURL
	}
	out, err := Call(ctx, client, url, ServiceConnectionManager, "GetProtocolInfo", nil)
	if err != nil {
		return Capabilities{}, err
	}
	return parseSinks(out["Sink"]), nil
}

// parseSinks reads the format list out of a GetProtocolInfo Sink string.
//
// Each entry is protocol:negotiation:content-format:additional-info. Only the content format
// and the LPCM rate parameter matter here. The rest is kept verbatim on Capabilities.Raw,
// because a later FLAC or gapless decision wants to read DLNA.ORG_PN itself rather than have
// it thrown away now.
func parseSinks(sink string) Capabilities {
	var caps Capabilities
	seen := map[string]bool{}
	for _, entry := range strings.Split(sink, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		if len(parts) < 3 {
			continue
		}
		if !strings.EqualFold(parts[0], "http-get") && parts[0] != "*" {
			// File and rtp transports are not something this server can offer a renderer.
			continue
		}
		token := canonicalFormat(parts[2])
		if token != "" && !seen[token] {
			seen[token] = true
			caps.Formats = append(caps.Formats, token)
		}
		for _, param := range strings.Split(parts[2], ";")[1:] {
			name, value, ok := strings.Cut(param, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(name), "rate") {
				continue
			}
			if rate, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && rate > caps.MaxRate {
				caps.MaxRate = rate
			}
		}
	}
	if len(caps.Formats) == 0 {
		// A renderer that advertised nothing still has to take LPCM by the DLNA spec, and
		// saying so is what keeps the format choice from failing closed.
		caps.Formats = []string{formatLPCM}
	}
	caps.Raw = sink
	return caps
}

// SetAVTransportURI tells the renderer what to play. The URI must be reachable from the device;
// the server's raw-stream endpoint is the usual target.
func (r Renderer) SetAVTransportURI(ctx context.Context, client *http.Client, uri, metadata string) error {
	if r.AVTransportURL == "" {
		return fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	_, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "SetAVTransportURI", []Arg{
		{Name: "InstanceID", Value: "0"},
		{Name: "CurrentURI", Value: uri},
		{Name: "CurrentURIMetaData", Value: metadata},
	})
	return err
}

// Play starts or resumes playback.
func (r Renderer) Play(ctx context.Context, client *http.Client, speed string) error {
	if r.AVTransportURL == "" {
		return fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	if speed == "" {
		speed = "1"
	}
	_, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "Play", []Arg{
		{Name: "InstanceID", Value: "0"},
		{Name: "Speed", Value: speed},
	})
	return err
}

// Stop halts playback and resets the transport to idle.
func (r Renderer) Stop(ctx context.Context, client *http.Client) error {
	if r.AVTransportURL == "" {
		return fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	_, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "Stop", []Arg{
		{Name: "InstanceID", Value: "0"},
	})
	return err
}

// Pause suspends playback. The renderer may not support it; a caller that gets an error should
// fall back to Stop.
func (r Renderer) Pause(ctx context.Context, client *http.Client) error {
	if r.AVTransportURL == "" {
		return fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	_, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "Pause", []Arg{
		{Name: "InstanceID", Value: "0"},
	})
	return err
}

// GetPositionInfo asks the renderer where it is in the current track. The response includes the
// track URI, duration, and current position as time strings (HH:MM:SS).
func (r Renderer) GetPositionInfo(ctx context.Context, client *http.Client) (trackURI, duration, position string, err error) {
	if r.AVTransportURL == "" {
		return "", "", "", fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	out, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "GetPositionInfo", []Arg{
		{Name: "InstanceID", Value: "0"},
	})
	if err != nil {
		return "", "", "", err
	}
	return out["TrackURI"], out["TrackDuration"], out["RelTime"], nil
}

// Seek moves the renderer within the current track. Absolute time is the unit every
// renderer implements; REL_TIME and ABS_COUNT are optional, and a device that supports
// none of them answers with a 701-ish fault this surfaces as an error.
func (r Renderer) Seek(ctx context.Context, client *http.Client, target time.Duration) error {
	if r.AVTransportURL == "" {
		return fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	_, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "Seek", []Arg{
		{Name: "InstanceID", Value: "0"},
		{Name: "Unit", Value: "ABS_TIME"},
		{Name: "Target", Value: timeString(target)},
	})
	return err
}

// GetTransportInfo reports where the transport is: STOPPED, PLAYING, PAUSED_PLAYING,
// TRANSITIONING or NO_MEDIA, plus its state change. This is the cheap question — one short
// reply, no position parsing — so it is what a liveness poll asks between position reads.
func (r Renderer) GetTransportInfo(ctx context.Context, client *http.Client) (state, status string, err error) {
	if r.AVTransportURL == "" {
		return "", "", fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	out, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "GetTransportInfo", []Arg{
		{Name: "InstanceID", Value: "0"},
	})
	if err != nil {
		return "", "", err
	}
	return out["CurrentTransportState"], out["CurrentTransportStatus"], nil
}

// ClockSeconds reads a UPnP clock string ("0:03:24", "00:03:24.500") into seconds. A device
// that answers NOT_IMPLEMENTED for a position it does not track returns false rather than a
// confident zero, which is the difference between a stalled player and a silent one.
func ClockSeconds(v string) (float64, bool) { return parseTimeSeconds(v) }

// SetVolume sets the master volume. The level is 0–100; the renderer may clamp it.
func (r Renderer) SetVolume(ctx context.Context, client *http.Client, level int) error {
	if r.RenderingControlURL == "" {
		return fmt.Errorf("dlna: renderer lacks RenderingControl")
	}
	if level < 0 {
		level = 0
	}
	if level > 100 {
		level = 100
	}
	_, err := Call(ctx, client, r.RenderingControlURL, ServiceRenderingControl, "SetVolume", []Arg{
		{Name: "InstanceID", Value: "0"},
		{Name: "Channel", Value: "Master"},
		{Name: "DesiredVolume", Value: strconv.Itoa(level)},
	})
	return err
}

// GetVolume reads the master volume.
func (r Renderer) GetVolume(ctx context.Context, client *http.Client) (int, error) {
	if r.RenderingControlURL == "" {
		return 0, fmt.Errorf("dlna: renderer lacks RenderingControl")
	}
	out, err := Call(ctx, client, r.RenderingControlURL, ServiceRenderingControl, "GetVolume", []Arg{
		{Name: "InstanceID", Value: "0"},
		{Name: "Channel", Value: "Master"},
	})
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out["CurrentVolume"])
}

// SetNextAVTransportURI preloads the item the renderer must take over at the
// end of the current one. A renderer that supports it (the DMP-A6's SCPD does,
// measured 2026-12-25) crosses the track boundary inside its own pipeline: no
// server round trip, no transport stop, no silent-start race — the seamless
// advance DLNA was designed for.
func (r Renderer) SetNextAVTransportURI(ctx context.Context, client *http.Client, uri, metadata string) error {
	if r.AVTransportURL == "" {
		return fmt.Errorf("dlna: renderer lacks AVTransport")
	}
	_, err := Call(ctx, client, r.AVTransportURL, ServiceAVTransport, "SetNextAVTransportURI", []Arg{
		{Name: "InstanceID", Value: "0"},
		{Name: "NextURI", Value: uri},
		{Name: "NextURIMetaData", Value: metadata},
	})
	return err
}
