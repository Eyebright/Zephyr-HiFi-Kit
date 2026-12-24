package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"hifihub/agent/internal/remotecontrol"
	"hifihub/agent/internal/ui"
)

type localPlaybackSource interface {
	Playback() ui.PlaybackState
	Secret() string
}

func localPlaybackControl(listenAddr string, source localPlaybackSource) func(context.Context, remotecontrol.Action) error {
	baseURL, err := loopbackConsoleURL(listenAddr)
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(ctx context.Context, action remotecontrol.Action) error {
		if err != nil {
			return err
		}
		playback := source.Playback()
		if action == remotecontrol.ActionStop && !playback.Playing && playback.State != "playing" && playback.State != "paused" {
			return nil
		}
		path, reqBody, err := playbackActionRequest(action, playback)
		if err != nil {
			return err
		}
		var bodyReader io.Reader
		if reqBody != nil {
			bodyReader = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bodyReader)
		if err != nil {
			return err
		}
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Node-Secret", source.Secret())
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			msg := strings.TrimSpace(string(body))
			if msg == "" {
				msg = resp.Status
			}
			return fmt.Errorf("本地播放接口返回 %d: %s", resp.StatusCode, msg)
		}
		return nil
	}
}

func loopbackConsoleURL(listenAddr string) (string, error) {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "", fmt.Errorf("无效的本机控制台监听地址: %w", err)
	}
	if host == "" || net.ParseIP(host).IsUnspecified() {
		if strings.Contains(host, ":") {
			host = "::1"
		} else {
			host = "127.0.0.1"
		}
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

func playbackActionRequest(action remotecontrol.Action, playback ui.PlaybackState) (string, []byte, error) {
	switch action {
	case remotecontrol.ActionPlay:
		return "/local/api/playback/play", nil, nil
	case remotecontrol.ActionTogglePause:
		if playback.Playing || playback.State == "playing" || playback.State == "paused" {
			return "/local/api/playback/pause", nil, nil
		}
		return "/local/api/playback/play", nil, nil
	case remotecontrol.ActionStop:
		return "/local/api/playback/stop", nil, nil
	case remotecontrol.ActionNext:
		return "/local/api/playback/next", nil, nil
	case remotecontrol.ActionPrev:
		return "/local/api/playback/prev", nil, nil
	case remotecontrol.ActionVolumeUp, remotecontrol.ActionVolumeDown, remotecontrol.ActionMuteToggle:
		// The ZAT snapshot is the single source of truth for the volume: the
		// console slider and the server both read the same field, so stepping
		// from it keeps all three in sync without any new state here.
		target, err := volumeRequestBody(action, playback.Volume)
		if err != nil {
			return "", nil, err
		}
		return "/local/api/playback/volume", target, nil
	default:
		return "", nil, fmt.Errorf("未知遥控器动作: %q", action)
	}
}

const (
	// remoteVolumeStep is one press of KEY_VOLUMEUP/KEY_VOLUMEDOWN, in percent.
	remoteVolumeStep = 5
	// remoteUnmuteVolume is where KEY_MUTE returns when the snapshot holds no
	// pre-mute value to restore: the ZAT soft volume has no memory of its own,
	// and inventing one here would race the console slider.
	remoteUnmuteVolume = 50
)

// volumeRequestBody renders the JSON body for the local volume endpoint.
func volumeRequestBody(action remotecontrol.Action, current int) ([]byte, error) {
	target := current
	switch action {
	case remotecontrol.ActionVolumeUp:
		target = current + remoteVolumeStep
	case remotecontrol.ActionVolumeDown:
		target = current - remoteVolumeStep
	case remotecontrol.ActionMuteToggle:
		if current > 0 {
			target = 0
		} else {
			target = remoteUnmuteVolume
		}
	}
	if target < 0 {
		target = 0
	}
	if target > 100 {
		target = 100
	}
	return []byte(fmt.Sprintf(`{"volume":%d}`, target)), nil
}
