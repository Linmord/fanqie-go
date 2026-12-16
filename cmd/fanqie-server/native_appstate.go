package main

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync"

	"fanqie-go/internal/store"
)

var appStateMu sync.Mutex

func appStateHandlers() map[string]methodFunc {
	return map[string]methodFunc{
		"getAppState": func(map[string]any) (any, error) {
			appStateMu.Lock()
			defer appStateMu.Unlock()
			return store.GetAppState(), nil
		},
		"saveAppState": func(p map[string]any) (any, error) {
			state, ok := p["state"].(map[string]any)
			if !ok {
				return nil, errors.New("缺少界面状态")
			}
			appStateMu.Lock()
			defer appStateMu.Unlock()
			return store.SaveAppState(state), nil
		},
		"getBackgroundImage": func(map[string]any) (any, error) {
			appStateMu.Lock()
			defer appStateMu.Unlock()
			data := store.GetBackgroundImage()
			if len(data) == 0 {
				return map[string]any{"data": ""}, nil
			}
			return map[string]any{"data": base64.StdEncoding.EncodeToString(data)}, nil
		},
		"saveBackgroundImage": func(p map[string]any) (any, error) {
			raw, _ := p["data"].(string)
			if i := strings.Index(raw, ","); strings.HasPrefix(raw, "data:") && i > 0 {
				raw = raw[i+1:]
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
			if err != nil {
				return nil, errors.New("background image is not valid base64")
			}
			appStateMu.Lock()
			defer appStateMu.Unlock()
			if err := store.SaveBackgroundImage(data); err != nil {
				return nil, err
			}
			return map[string]any{"saved": true, "bytes": len(data)}, nil
		},
		"removeBackgroundImage": func(map[string]any) (any, error) {
			appStateMu.Lock()
			defer appStateMu.Unlock()
			if err := store.RemoveBackgroundImage(); err != nil {
				return nil, err
			}
			return map[string]any{"removed": true}, nil
		},
	}
}
