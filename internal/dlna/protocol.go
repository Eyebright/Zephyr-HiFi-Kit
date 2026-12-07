package dlna

import (
	"context"
	"net/http"
	"strconv"
	"strings"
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
