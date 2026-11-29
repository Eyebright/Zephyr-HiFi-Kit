package main

import (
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
		path, err := playbackActionPath(action, playback)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, nil)
		if err != nil {
			return err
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

func playbackActionPath(action remotecontrol.Action, playback ui.PlaybackState) (string, error) {
	switch action {
	case remotecontrol.ActionPlay:
		return "/local/api/playback/play", nil
	case remotecontrol.ActionTogglePause:
		if playback.Playing || playback.State == "playing" || playback.State == "paused" {
			return "/local/api/playback/pause", nil
		}
		return "/local/api/playback/play", nil
	case remotecontrol.ActionStop:
		return "/local/api/playback/stop", nil
	case remotecontrol.ActionNext:
		return "/local/api/playback/next", nil
	case remotecontrol.ActionPrev:
		return "/local/api/playback/prev", nil
	default:
		return "", fmt.Errorf("未知遥控器动作: %q", action)
	}
}
