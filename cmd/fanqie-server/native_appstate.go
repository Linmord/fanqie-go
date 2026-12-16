package main

import (
	"errors"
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
	}
}
