# WebView2Loader.dll

The import loader for Microsoft Edge WebView2, shipped beside `zephyr-remote.exe` so the remote
client can host the server console in a real browser surface without a browser install.

## Provenance

- File: `WebView2Loader.dll`, version **1.0.4370.26** (`Microsoft Edge Embedded Browser WebView
  Loader`, Microsoft Corporation).
- Source: the Microsoft **WebView2 SDK** NuGet package (`Microsoft.Web.WebView2`, the
  `build/native/x64/WebView2Loader.dll` payload of the matching SDK version).
- Redistribution of this loader is permitted by the WebView2 SDK licence when it ships as part of
  an application — which is the only way it is used here: it is never linked into the Go binary,
  it is loaded at runtime from beside the exe (see `cmd/zephyr-remote/webview2_windows.go`,
  `WebView2Loader()`), and the browser engine itself (`msedgewebview2.exe`) is not bundled —
  Windows resolves it through the Evergreen WebView2 Runtime already present on Windows 11 and
  most updated Windows 10 machines.

## Verification

`SHA256SUMS` pins the exact bytes:

```
37996d81f0f3a13e93549f74f722fce25d70b00e93e4a470c34b75d7231bfd1d *WebView2Loader.dll
```

`scripts/build-release.sh` copies this file into `remote/` in the Windows bundle verbatim. If the
loader ever needs an upgrade, replace the DLL, regenerate `SHA256SUMS`, and bump the version noted
above — a release is never assembled around a binary nobody checked.
