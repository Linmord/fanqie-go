package appapi

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fanqie-go/internal/appsign"
	"fanqie-go/internal/fcutil"
)

// v5VideoTabURL 是番茄 App（aid=1967）新版 v5 签名的 video_tab GET 取流门。
const v5VideoTabURL = "https://api5-normal-sinfonlineb.fqnovel.com/reading/bookapi/video_tab/multi_video_model/v1/"

// VideoPlayV5 用 v04.10.03 版 v5 签名（x-helios / x-medusa / x-khronos）走 video_tab GET 门
// 取某一集的播放信息；返回结构与旧 VideoPlay 相同（data.video_model_data.<id>.video_model）。
// 设备不设软预算；首次空响应即视为额度耗尽，直接注册新设备重试。
func (a *AppApi) VideoPlayV5(videoID string) (string, error) {
	tried := make(map[string]bool)
	var lastErr error
	for i := 0; i < v5MaxAttempts; i++ {
		lease, err := a.acquireV5Lease(tried)
		if err != nil {
			if lastErr != nil {
				return "", fmt.Errorf("短剧取流尝试 %d 台设备仍失败: %w", len(tried), lastErr)
			}
			return "", err
		}
		body, err := a.videoPlayV5Lease(videoID, lease)
		if err == nil {
			return body, nil
		}
		if !errors.Is(err, errEmptyBody) {
			return "", err
		}
		lastErr = err
		tried[lease.deviceID] = true
	}
	return "", fmt.Errorf("短剧取流连续尝试 %d 台设备仍为空响应: %w", len(tried), lastErr)
}

func (a *AppApi) videoPlayV5Once(videoID string) (string, error) {
	lease, err := a.acquireV5Lease(nil)
	if err != nil {
		return "", err
	}
	return a.videoPlayV5Lease(videoID, lease)
}

func (a *AppApi) videoPlayV5Lease(videoID string, lease v5Lease) (body string, err error) {
	outcome := v5OutcomeAbort
	defer func() {
		a.finishV5Lease(lease, outcome)
	}()

	rd := lease.ready
	a.throttle(rd.Device.DeviceID)
	cdid := strings.TrimSpace(rd.Device.CdID)
	if cdid == "" {
		cdid = strings.TrimSpace(rd.Device.OpenUDID)
	}
	extra := [][2]string{
		{"video_id", videoID},
		{"video_id_type", "0"},
		{"device_level", "1"},
		{"need_all_video_definition", "1"},
		{"need_mp4_align", "0"},
		{"use_os_player", "0"},
		{"video_platform", "1024"},
		{"source", "0"},
		{"from_video_id", ""},
	}
	signed, err := appsign.SignPlaybackV5Get(v5VideoTabURL, extra, appsign.V5Identity{
		DeviceID:  rd.Device.DeviceID,
		InstallID: rd.Device.InstallID,
		Cdid:      cdid,
	})
	if err != nil {
		return "", err
	}
	res, err := fcutil.Get(signed.URL).Headers(signed.Headers).Timeout(TIMEOUT).Send()
	if err != nil {
		return "", err
	}
	a.lastMu.Lock()
	a.lastRequest = time.Now()
	a.lastMu.Unlock()
	if res.Status != 200 {
		return "", fmt.Errorf("APP 接口返回 HTTP %d", res.Status)
	}
	if len(res.Body) == 0 {
		outcome = v5OutcomeEmpty
		return "", errEmptyBody
	}
	outcome = v5OutcomeSuccess
	return string(res.Body), nil
}
