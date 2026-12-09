module hifihub/server

go 1.27.4

require (
	github.com/google/uuid v1.6.0
	github.com/mewkiz/flac v1.0.14
	github.com/mozillazg/go-pinyin v0.20.0
	github.com/simonhull/audiometa v0.16.0
	github.com/ulikunitz/xz v0.5.18
	golang.org/x/crypto v0.59.0
	golang.org/x/image v0.48.0
	golang.org/x/sys v0.50.0
	golang.org/x/text v0.44.0
	hifihub/zat v0.0.0
	modernc.org/sqlite v1.62.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/icza/bitio v1.1.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mewkiz/pkg v0.0.0-20250417130911-3f050ff8c56d // indirect
	github.com/mewpkg/term v0.0.0-20241026122259-37a80af23985 // indirect
	github.com/miekg/dns v1.1.62 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/mod v0.42.0 // indirect
	golang.org/x/net v0.62.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/tools v0.52.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace hifihub/zat => ./zat

replace github.com/mewkiz/flac => ./third_party/flac

replace github.com/icza/bitio => ./third_party/bitio

replace github.com/mewkiz/pkg => ./third_party/mewkiz-pkg

replace github.com/mewpkg/term => ./third_party/mewpkg-term
