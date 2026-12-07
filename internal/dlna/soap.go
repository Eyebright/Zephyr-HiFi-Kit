package dlna

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// UPnP service types the server drives. A renderer that lacks one of them simply does not
// get the matching control: the console shows what was advertised rather than pretending a
// volume slider works on a device with no RenderingControl.
const (
	ServiceAVTransport       = "urn:schemas-upnp-org:service:AVTransport:1"
	ServiceRenderingControl  = "urn:schemas-upnp-org:service:RenderingControl:1"
	ServiceConnectionManager = "urn:schemas-upnp-org:service:ConnectionManager:1"
	// ServiceGapless is the AVTransport gapless extension. Its presence is the only honest
	// signal a device description gives about transitions without a gap, so the gapless
	// capability comes from here rather than from a guess about the brand.
	ServiceGapless = "urn:schemas-avt-org:avtransport:extension:gapless:1"
)

// maxSOAPBody bounds one reply. A renderer is a consumer device on the LAN, not a trusted
// API: an answer that keeps growing is cut off rather than buffered.
const maxSOAPBody = 4 << 20

// soapEnvelope is the envelope namespace. The encoder derives the prefixes from it, so the
// request carries no hand-written xmlns attributes.
const soapEnvelope = "http://schemas.xmlsoap.org/soap/envelope/"

// Arg is one SOAP argument. Names are XML local names, so no attribute or namespace can be
// smuggled through them.
type Arg struct {
	Name  string
	Value string
}

// Call performs one SOAP action and returns the response's output arguments by name.
//
// Values go through the XML encoder rather than into a text template, because what reaches
// here includes track titles and artist names a library owner typed. A title must not be
// able to close the envelope and add actions of its own.
func Call(ctx context.Context, client *http.Client, url, serviceType, action string, args []Arg) (map[string]string, error) {
	body, err := envelope(serviceType, action, args)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	// The whole "service-type#action" string is the quoted SOAPAction value; quoting only the
	// service type is a common mistake and strict renderers reject it.
	req.Header.Set("SOAPAction", fmt.Sprintf("%q", serviceType+"#"+action))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSOAPBody))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		// UPnP reports a rejected action as HTTP 500 plus a Fault envelope, so the fault
		// text is what actually names the reason (402 invalid args, 718 bad URI).
		if code, reason := fault(raw); reason != "" {
			return nil, fmt.Errorf("dlna: %s %s: %s (%s)", action, urlHost(url), reason, code)
		}
		return nil, fmt.Errorf("dlna: %s %s: HTTP %d", action, urlHost(url), resp.StatusCode)
	}
	return outputs(raw, action+"Response")
}

func envelope(serviceType, action string, args []Arg) ([]byte, error) {
	if !safeName(action) {
		return nil, fmt.Errorf("dlna: unsafe action name %q", action)
	}
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
	enc := xml.NewEncoder(&buf)
	// The namespace names go into the element names rather than into hand-written xmlns
	// attributes: the encoder then emits its own prefixes and every closing token matches the
	// opening one it was paired with.
	envelopeName := xml.Name{Space: soapEnvelope, Local: "Envelope"}
	bodyName := xml.Name{Space: soapEnvelope, Local: "Body"}
	actionName := xml.Name{Space: serviceType, Local: action}
	for _, name := range []xml.Name{envelopeName, bodyName, actionName} {
		if err := enc.EncodeToken(xml.StartElement{Name: name}); err != nil {
			return nil, err
		}
	}
	for _, a := range args {
		if !safeName(a.Name) {
			return nil, fmt.Errorf("dlna: unsafe argument name %q", a.Name)
		}
		name := xml.Name{Space: serviceType, Local: a.Name}
		if err := enc.EncodeToken(xml.StartElement{Name: name}); err != nil {
			return nil, err
		}
		if err := enc.EncodeToken(xml.CharData(a.Value)); err != nil {
			return nil, err
		}
		if err := enc.EncodeToken(xml.EndElement{Name: name}); err != nil {
			return nil, err
		}
	}
	for _, name := range []xml.Name{actionName, bodyName, envelopeName} {
		if err := enc.EncodeToken(xml.EndElement{Name: name}); err != nil {
			return nil, err
		}
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// outputs reads the direct children of the response element — an action called X answers
// inside XResponse — into a flat map. Nested values (DIDL-Lite is itself an XML document
// carried as text) stay inside the text of their parent element, which is what every caller
// here wants.
func outputs(raw []byte, action string) (map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	out := map[string]string{}
	entered := false
	var path []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch v := tok.(type) {
		case xml.StartElement:
			path = append(path, v.Name.Local)
			if at(path, "Envelope", "Body", action) {
				entered = true
			}
		case xml.EndElement:
			if entered && at(path, "Envelope", "Body", action) {
				return out, nil
			}
			if len(path) > 0 {
				path = path[:len(path)-1]
			}
		case xml.CharData:
			if !entered || len(path) != 4 {
				continue
			}
			if text := strings.TrimSpace(string(v)); text != "" {
				out[path[3]] = text
			}
		}
	}
	if entered {
		return out, nil
	}
	return nil, fmt.Errorf("dlna: reply has no %s response", action)
}

// at reports whether the open element path is exactly the named chain.
func at(path []string, want ...string) bool {
	if len(path) != len(want) {
		return false
	}
	for i := range want {
		if path[i] != want[i] {
			return false
		}
	}
	return true
}

// fault pulls the human-readable reason out of a SOAP Fault envelope.
func fault(raw []byte) (code, reason string) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var path []string
	inFault := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return code, reason
		}
		switch v := tok.(type) {
		case xml.StartElement:
			path = append(path, v.Name.Local)
			if v.Name.Local == "Fault" {
				inFault = true
			}
		case xml.EndElement:
			if len(path) > 0 {
				if path[len(path)-1] == "Fault" {
					inFault = false
				}
				path = path[:len(path)-1]
			}
		case xml.CharData:
			// The errorCode lives under detail/UPnPError, whose depth a device chooses, so
			// these are matched by leaf name inside the Fault rather than by a full path.
			t := strings.TrimSpace(string(v))
			if t == "" || !inFault || len(path) == 0 {
				continue
			}
			switch path[len(path)-1] {
			case "faultstring":
				reason = t
			case "errorCode":
				code = t
			}
		}
	}
}

func safeName(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

func urlHost(u string) string {
	i := strings.Index(u, "://")
	if i < 0 {
		return u
	}
	rest := u[i+3:]
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		return rest[:j]
	}
	return rest
}

// defaultTimeout bounds one description or SOAP exchange. A renderer whose HTTP server has
// hung must not hold a console request open, and the discovery loop wants to move on to the
// next device instead.
const defaultTimeout = 5 * time.Second
