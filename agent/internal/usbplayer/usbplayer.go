package usbplayer

import "hifihub/zat"

// Device is one USB DAC advertised to the ZAT source.
type Device struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Formats     []zat.Format `json:"formats"`
	Rates       []int        `json:"rates"`
	MaxChannels int          `json:"max_channels"`
	DoP         bool         `json:"dop"`
	MQA         bool         `json:"mqa"`
	// HwVolume marks a UAC2 feature unit whose master volume is writable: the
	// player programs the DAC through SET_CUR instead of asking for soft volume.
	// VolumeUnit and VolumeIface locate that control for the GET_RANGE probe.
	HwVolume    bool `json:"hw_volume,omitempty"`
	VolumeUnit  int  `json:"volume_unit,omitempty"`
	VolumeIface int  `json:"volume_iface,omitempty"`
}

// Request asks the Android USB host to claim and configure one output.
type Request struct {
	Device   string     `json:"device"`
	Format   zat.Format `json:"format"`
	Rate     int        `json:"rate"`
	Channels int        `json:"channels"`
	DoP      bool       `json:"dop,omitempty"`
	DSDRate  int        `json:"dsd_rate,omitempty"`
}

// Response describes the claimed isochronous stream.
type Response struct {
	FD              int    `json:"fd"`
	Endpoint        int    `json:"endpoint"`
	FeedbackEndpoint int   `json:"feedback_endpoint"`
	Rate            int    `json:"rate"`
	Channels        int    `json:"channels"`
	Subslot         int    `json:"subslot"`
	FramesPerSecond int    `json:"frames_per_second"`
	BitPerfect      bool   `json:"bit_perfect"`
	Interface       int    `json:"interface"`
	Alt             int    `json:"alt"`
	Detail          string `json:"detail,omitempty"`
}

// Provider owns the Android USB permission, interface claim and control transfers.
type Provider interface {
	Devices() []Device
	Open(Request) (Response, error)
	Close() error
}
