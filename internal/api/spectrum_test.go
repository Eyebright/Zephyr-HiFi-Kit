package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestNodeSpectrumUnavailableWithoutZAT(t *testing.T) {
	a := adminTestAPI(t)
	r := httptest.NewRequest("GET", "http://localhost/api/v1/nodes/n1/spectrum", nil)
	w := httptest.NewRecorder()
	a.nodeSpectrum(w, r)
	if w.Code != http.StatusServiceUnavailable || !bytes.Contains(w.Body.Bytes(), []byte("zat_unavailable")) {
		t.Fatalf("spectrum without transport = %d %s", w.Code, w.Body.String())
	}
}

func TestNodeSpectrumValidationAndInactiveFallback(t *testing.T) {
	base, _, _, _ := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "spec-api")
	otherID := registerNode(t, base, "spec-api-other")
	key := nid + "::default"

	for _, bad := range []string{"not-a-key", otherID + "::default"} {
		s, b := doJSON(t, "GET", base+"/nodes/"+nid+"/spectrum?device_key="+url.QueryEscape(bad), nil)
		if s != http.StatusBadRequest || mustJSON(t, b)["code"] != "invalid_playback_device" {
			t.Fatalf("bad device_key %q: %d %s", bad, s, b)
		}
	}

	s, b := doJSON(t, "GET", base+"/nodes/"+nid+"/spectrum?device_key="+url.QueryEscape(key), nil)
	if s != http.StatusOK {
		t.Fatalf("offline spectrum: %d %s", s, b)
	}
	payload := mustJSON(t, b)
	if payload["active"] != false || payload["node_id"] != nid || payload["device_key"] != key {
		t.Fatalf("offline spectrum payload: %s", b)
	}
	bands, ok := payload["bands"].([]any)
	if !ok || len(bands) != 0 {
		t.Fatalf("offline spectrum bands: %s", b)
	}
}

func TestNodeSpectrumRequiresPlayScope(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "spec-gate")
	path := "/nodes/" + nid + "/spectrum?device_key=" + url.QueryEscape(nid+"::default")
	pairingGate(a)
	c := newLANClient(t, a)
	if w := c.call("GET", path, ""); w.Code != http.StatusUnauthorized || !bytes.Contains(w.Body.Bytes(), []byte("play_pairing_required")) {
		t.Fatalf("unpaired spectrum: %d %s", w.Code, w.Body.String())
	}
	if s, b := doJSON(t, "GET", base+path, nil); s != http.StatusOK {
		t.Fatalf("loopback spectrum: %d %s", s, b)
	}
}
