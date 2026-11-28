//go:build !android

package androidcore

import "hifihub/agent/internal/zatclient"

func installUSB(*zatclient.Client) {}
