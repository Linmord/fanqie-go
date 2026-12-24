module fanqie-go

go 1.27.3

require (
	github.com/coder/websocket v1.8.15
	github.com/egoist/mygo v0.10.0
	github.com/gen2brain/h265 v0.3.3
	github.com/modelcontextprotocol/go-sdk v1.8.0
	github.com/webview/webview_go v0.0.0-20240831120633-6173450d4dd6
)

require (
	github.com/andybalholm/brotli v1.0.6 // indirect
	github.com/cloudflare/circl v1.6.2 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/hajimehoshi/go-mp3 v0.3.4 // indirect
	github.com/klauspost/compress v1.18.6 // indirect
	github.com/refraction-networking/utls v1.7.0 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/tphakala/go-aac v0.7.1 // indirect
	github.com/tphakala/simd v1.11.0 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/crypto v0.57.0 // indirect
	golang.org/x/image v0.46.0 // indirect
	golang.org/x/net v0.59.0 // indirect
	golang.org/x/oauth2 v0.35.0 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	golang.org/x/time v0.15.0 // indirect
)

// fanqie-go: 本地补丁版 webview_go，支持 WEBVIEW2_USER_DATA_FOLDER。
replace github.com/webview/webview_go => ./third_party/webview_go
