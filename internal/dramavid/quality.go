package dramavid

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// QualityHeight 解析显式数字档位（1080p -> 1080，540p -> 540，4k -> 2160）。
// 空档位、自动档或无法识别的标签返回 0，表示不做分辨率下限校验。
func QualityHeight(label string) int {
	s := strings.ToLower(strings.TrimSpace(label))
	if s == "" {
		return 0
	}
	if s == "4k" {
		return 2160
	}
	if !strings.HasSuffix(s, "p") {
		return 0
	}
	digits := s[:len(s)-1]
	if digits == "" {
		return 0
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return 0
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// ArtifactQualityLabel 从成品文件名里解析显式档位标签（如 `<id>_1080p.mp4`、
// `<id>_720p_hevc.mp4`、`<id>_540p.h264.mp4`）。无后缀的自动档/旧文件返回空。
func ArtifactQualityLabel(path string) string {
	base := strings.ToLower(filepath.Base(path))
	if strings.Contains(base, ".invalid-") || strings.HasSuffix(base, ".part") || strings.HasSuffix(base, ".part.mp4") {
		return ""
	}
	base = strings.TrimSuffix(base, ".mp4")
	base = strings.TrimSuffix(base, ".h264")
	for _, tok := range strings.Split(base, "_") {
		if tok == "4k" {
			return tok
		}
		if strings.HasSuffix(tok, "p") && QualityHeight(tok) > 0 {
			return tok
		}
	}
	return ""
}

// ValidateArtifactQuality 校验成品实际视频轨是否满足显式档位下限：
// `<n>p` 要求实际高度 >= n（540p 允许 576），且宽高 > 0。文件不存在时返回 nil，
// 交给调用方原有存在性判断；宽高无法解析（老夹具/异常容器）时保留原有 MP4 结构判定，
// 避免误伤合法历史文件。
func ValidateArtifactQuality(path, quality string) error {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() < 16 {
		return nil
	}
	if !validMP4File(path) {
		return errors.New("成品文件损坏或不是完整 MP4，已拒绝缓存")
	}
	return validateArtifactQuality(path, quality)
}

// ValidateArtifactPath 按文件名里的显式档位校验成品，无档位标签时只做 MP4 结构校验。
func ValidateArtifactPath(path string) error {
	if !validMP4File(path) {
		return errors.New("成品文件损坏或不是完整 MP4，已拒绝缓存")
	}
	return validateArtifactQuality(path, ArtifactQualityLabel(path))
}

func validateArtifactQuality(path, quality string) error {
	floor := QualityHeight(quality)
	if floor <= 0 {
		return nil
	}
	info := ProbeVideoInfo(path)
	if !info.HasVideo || info.Width <= 0 || info.Height <= 0 {
		// 无法解析宽高时保留原判定，避免误伤。
		return nil
	}
	if info.Height < floor {
		return fmt.Errorf("片源清晰度与所选 %s 不一致（实际 %dp），已拒绝缓存", strings.TrimSpace(quality), info.Height)
	}
	return nil
}

// QuarantineArtifact 把不合格成品改名移出活动缓存路径（`*.invalid-<ts>.mp4`），
// 不删除用户文件；Windows 上若旧文件仍被占用也能为重新落盘让路。
func QuarantineArtifact(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("空路径")
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	ts := time.Now().UnixNano()
	var target string
	for i := 0; i < 100; i++ {
		suffix := fmt.Sprintf(".invalid-%d", ts)
		if i > 0 {
			suffix = fmt.Sprintf(".invalid-%d-%d", ts, i)
		}
		target = filepath.Join(dir, stem+suffix+".mp4")
		if _, err := os.Stat(target); os.IsNotExist(err) {
			break
		}
	}
	if err := os.Rename(path, target); err != nil {
		return "", err
	}
	probeCache.Delete(path)
	invalidateDirIndex(dir)
	return target, nil
}

// FinalizeArtifact 在落盘前校验临时成品，并安全替换目标文件：
// 旧目标若是脏缓存先改名隔离，若合法则先移走再原子替换，保证 Windows 可覆盖。
func FinalizeArtifact(tmp, out, quality string) error {
	if strings.TrimSpace(quality) == "" {
		quality = ArtifactQualityLabel(out)
	}
	if err := ValidateArtifactQuality(tmp, quality); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return replaceArtifact(tmp, out)
}

func replaceArtifact(tmp, out string) error {
	if _, err := os.Stat(out); err == nil {
		if verr := ValidateArtifactPath(out); verr != nil {
			if _, qerr := QuarantineArtifact(out); qerr != nil {
				return fmt.Errorf("隔离旧成品失败: %w", qerr)
			}
		} else {
			backup := fmt.Sprintf("%s.replace-%d.tmp", out, time.Now().UnixNano())
			if rerr := os.Rename(out, backup); rerr != nil {
				return fmt.Errorf("移走旧成品失败: %w", rerr)
			}
			if rerr := os.Rename(tmp, out); rerr != nil {
				_ = os.Rename(backup, out)
				return rerr
			}
			_ = os.Remove(backup)
			probeCache.Delete(out)
			invalidateDirIndex(filepath.Dir(out))
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, out); err != nil {
		if _, sterr := os.Stat(out); sterr == nil {
			_ = os.Remove(out)
			if err2 := os.Rename(tmp, out); err2 == nil {
				probeCache.Delete(out)
				invalidateDirIndex(filepath.Dir(out))
				return nil
			}
		}
		return err
	}
	probeCache.Delete(out)
	invalidateDirIndex(filepath.Dir(out))
	return nil
}
