package main

// update.go 提供「检查更新」：前端在「开源与关于」弹窗里点一下，
// 网关去公开仓问最新版本号，再和自身版本比。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// 公开发布的地方：用户下载入口，也是检查更新的数据源
	releaseRepo = "Linmord/fanqie-desktop-enhanced"
	releasePage = "https://github.com/Linmord/fanqie-desktop-enhanced/releases/latest"

	versionJSONURL = "https://raw.githubusercontent.com/Linmord/fanqie-desktop-enhanced/main/version.json"
	releaseAPIURL  = "https://api.github.com/repos/Linmord/fanqie-desktop-enhanced/releases/latest"

	updateTimeout = 8 * time.Second
)

var updateClient = &http.Client{Timeout: updateTimeout}

// checkUpdate 依次尝试两个数据源：先 raw.githubusercontent 上的 version.json
// （不受 API 限流，国内也更容易连上），再退到 GitHub Releases API。
func checkUpdate(current string) (any, error) {
	latest, notes, source := fetchVersionJSON()
	if latest == "" {
		latest, notes, source = fetchLatestRelease()
	}
	if latest == "" {
		return nil, fmt.Errorf("查不到更新信息，请检查网络后重试")
	}
	return map[string]any{
		"current":   current,
		"latest":    strings.TrimPrefix(latest, "v"),
		"hasUpdate": compareVersion(latest, current) > 0,
		"url":       releasePage,
		"notes":     notes,
		"source":    source,
	}, nil
}

// fetchVersionJSON 读公开仓 main 上的 version.json：{"version":"1.2.3","notes":"…"}
func fetchVersionJSON() (version, notes, source string) {
	body, err := httpGet(versionJSONURL, "")
	if err != nil {
		return "", "", ""
	}
	body = trimBOM(body)
	var v struct {
		Version string `json:"version"`
		Notes   string `json:"notes"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Version == "" {
		return "", "", ""
	}
	return v.Version, v.Notes, "version.json"
}

// fetchLatestRelease 走 GitHub Releases API，字段多但可能触发限流。
func fetchLatestRelease() (version, notes, source string) {
	body, err := httpGet(releaseAPIURL, "application/vnd.github+json")
	if err != nil {
		return "", "", ""
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Body    string `json:"body"`
	}
	if err := json.Unmarshal(body, &rel); err != nil || rel.TagName == "" {
		return "", "", ""
	}
	return rel.TagName, rel.Body, "github-api"
}

// trimBOM 去掉 UTF-8 BOM——编辑器存出来的 json 常带它，json.Unmarshal 见到会直接报错。
func trimBOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
}

func httpGet(url, accept string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "fanqie-desktop/"+serverVersion)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// compareVersion 比较 "1.2.3"/"v1.2.3" 这类版本号，a>b 返回 1，相等 0，a<b 返回 -1。
// 非数字段按 0 处理，不足的段补齐，够用且不会因为 "1.10" 被当成 "1.1"。
func compareVersion(a, b string) int {
	as := versionParts(a)
	bs := versionParts(b)
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x > y {
			return 1
		}
		if x < y {
			return -1
		}
	}
	return 0
}

func versionParts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	// 去掉 -beta / +build 这类后缀
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return nil
	}
	fields := strings.Split(v, ".")
	out := make([]int, 0, len(fields))
	for _, f := range fields {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return out
}
