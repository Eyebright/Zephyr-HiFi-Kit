package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hifihub/server/internal/dsp"
)

// dspCall drives one DSP handler the way the router would: cookies and Origin come from the admin
// test request, and the path parameters are set explicitly because the handlers read PathValue.
func dspCall(t *testing.T, a *API, cookie *http.Cookie, handler http.HandlerFunc, method, body, id, hw string) *httptest.ResponseRecorder {
	t.Helper()
	r := adminTestRequest(method, body)
	if id != "" {
		r.SetPathValue("id", id)
	}
	if hw != "" {
		r.SetPathValue("hw", hw)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func dspErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("body is not JSON: %s", w.Body.String())
	}
	return payload.Code
}

func TestDSPPresetHandlers(t *testing.T) {
	a, _, cookie := maintenanceTestAPI(t)

	list := dspCall(t, a, cookie, a.dspPresets, "GET", "", "", "")
	if list.Code != http.StatusOK {
		t.Fatalf("preset list = %d %s", list.Code, list.Body.String())
	}
	var views []dsp.PresetView
	if err := json.Unmarshal(list.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views) != len(dsp.BuiltInViews()) {
		t.Fatalf("fresh install lists %d presets, want the %d reference curves", len(views), len(dsp.BuiltInViews()))
	}

	saved := dspCall(t, a, cookie, a.dspPresetSave, "POST", `{"name":"书房 + 低音","config":{"enabled":true,"preamp":-2,"bands":[6,0,0,0,0,0,0,0,0,0,0,0,0,0,-3,0],"mode":"graphic"}}`, "", "")
	if saved.Code != http.StatusOK {
		t.Fatalf("save = %d %s", saved.Code, saved.Body.String())
	}
	var view dsp.PresetView
	if err := json.Unmarshal(saved.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ID == "" || !view.User || view.NameZH != "书房 + 低音" {
		t.Fatalf("saved view = %+v", view)
	}
	if len(view.Bands) != dsp.BandCount {
		t.Fatalf("stored curve carries %d gains, want %d", len(view.Bands), dsp.BandCount)
	}

	after := dspCall(t, a, cookie, a.dspPresets, "GET", "", "", "")
	var grown []dsp.PresetView
	if err := json.Unmarshal(after.Body.Bytes(), &grown); err != nil {
		t.Fatal(err)
	}
	if len(grown) != len(views)+1 || grown[len(grown)-1].ID != view.ID {
		t.Fatalf("preset list after save = %d entries, tail %+v", len(grown), grown[len(grown)-1])
	}
	// A saved curve answers the device write path too: the label the console just picked must be one
	// the server accepts, and it must reach the device row verbatim.
	put := dspCall(t, a, cookie, a.setNodeDeviceDSP, "PUT", `{"enabled":true,"preset":"`+view.ID+`","preamp":-2,"bands":[6,0,0,0,0,0,0,0,0,0,0,0,0,0,-3,0],"mode":"graphic"}`, "node-1", "hw:1,0")
	if put.Code != http.StatusOK {
		t.Fatalf("device write refused a saved preset: %d %s", put.Code, put.Body.String())
	}

	for _, tc := range []struct {
		name, body string
		want       int
		wantCode   string
	}{
		{"blank name", `{"name":"  ","config":{"bands":[1]}}`, http.StatusBadRequest, "dsp_preset_invalid"},
		{"long name", `{"name":"` + strings.Repeat("曲", dsp.MaxPresetNameRunes+1) + `","config":{}}`, http.StatusBadRequest, "dsp_preset_invalid"},
		{"bad json", `{"name":`, http.StatusBadRequest, "bad_json"},
	} {
		w := dspCall(t, a, cookie, a.dspPresetSave, "POST", tc.body, "", "")
		if w.Code != tc.want || dspErrorCode(t, w) != tc.wantCode {
			t.Errorf("%s: %d/%s, want %d/%s", tc.name, w.Code, dspErrorCode(t, w), tc.want, tc.wantCode)
		}
	}
	for _, tc := range []struct {
		name, id string
		want     int
		wantCode string
	}{
		{"reference curve", "bass", http.StatusBadRequest, "dsp_preset_readonly"},
		{"unknown id", "no-such-preset", http.StatusNotFound, "dsp_preset_not_found"},
	} {
		w := dspCall(t, a, cookie, a.dspPresetDelete, "DELETE", "", tc.id, "")
		if w.Code != tc.want || dspErrorCode(t, w) != tc.wantCode {
			t.Errorf("%s: %d/%s, want %d/%s", tc.name, w.Code, dspErrorCode(t, w), tc.want, tc.wantCode)
		}
	}

	del := dspCall(t, a, cookie, a.dspPresetDelete, "DELETE", "", view.ID, "")
	if del.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", del.Code, del.Body.String())
	}
	final := dspCall(t, a, cookie, a.dspPresets, "GET", "", "", "")
	var back []dsp.PresetView
	if err := json.Unmarshal(final.Body.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if len(back) != len(views) {
		t.Fatalf("deleted preset still listed: %d entries", len(back))
	}
	// The device row keeps the gains it was built from, and the dead label reads back as custom.
	read := dspCall(t, a, cookie, a.nodeDeviceDSP, "GET", "", "node-1", "hw:1,0")
	if read.Code != http.StatusOK {
		t.Fatalf("device dsp read = %d %s", read.Code, read.Body.String())
	}
	if !strings.Contains(read.Body.String(), `"preset":"custom"`) || !strings.Contains(read.Body.String(), `"preamp":-2`) {
		t.Fatalf("dangling preset label did not degrade with the curve intact: %s", read.Body.String())
	}
}

// Naming a curve is an operator's act, so the write routes sit behind the same admin gate as the
// device write. The list stays open: the playback console needs it to render the dropdown.
func TestDSPPresetWritesRequireAdmin(t *testing.T) {
	a, _, _ := maintenanceTestAPI(t)
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"save", a.dspPresetSave},
		{"delete", a.dspPresetDelete},
	} {
		guard := a.requireSettingsAdmin(tc.handler)
		w := httptest.NewRecorder()
		guard(w, adminTestRequest("POST", `{}`))
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s without an admin session = %d, want 401", tc.name, w.Code)
		}
	}
	// The device write sits behind the same gate, so a preset name cannot be pushed onto a speaker by
	// a browser that has not unlocked the console.
	w := httptest.NewRecorder()
	a.requireSettingsAdmin(a.setNodeDeviceDSP)(w, adminTestRequest("PUT", `{}`))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("device dsp write = %d, want 401", w.Code)
	}
}

// A build without the transport still has reference curves to show, and it must say so rather than
// answer an empty dropdown or a panic.
func TestDSPHandlersWithoutTransport(t *testing.T) {
	a := adminTestAPI(t)
	list := dspCall(t, a, nil, a.dspPresets, "GET", "", "", "")
	if list.Code != http.StatusOK {
		t.Fatalf("preset list = %d %s", list.Code, list.Body.String())
	}
	var views []dsp.PresetView
	if err := json.Unmarshal(list.Body.Bytes(), &views); err != nil {
		t.Fatal(err)
	}
	if len(views) == 0 {
		t.Fatal("no reference curves without the transport service")
	}
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		id      string
	}{
		{"save", a.dspPresetSave, ""},
		{"delete", a.dspPresetDelete, "bass"},
		{"device read", a.nodeDeviceDSP, "node-1"},
		{"device write", a.setNodeDeviceDSP, "node-1"},
	} {
		w := dspCall(t, a, nil, tc.handler, "POST", `{"name":"x","config":{}}`, tc.id, "hw:1,0")
		if w.Code != http.StatusServiceUnavailable || dspErrorCode(t, w) != "zat_unavailable" {
			t.Errorf("%s without the transport = %d/%s, want 503/zat_unavailable", tc.name, w.Code, dspErrorCode(t, w))
		}
	}
}
