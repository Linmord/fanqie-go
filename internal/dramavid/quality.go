package dramavid

import (
	"errors"
	"fmt"
	"log"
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

// ValidateArtifactQuality 是写入/替换成品前的严格校验：
// 文件必须存在且不是目录、长度不小于 16 字节、是完整 MP4，并且能解析出
// 宽高均大于 0 的视频轨；显式数字档位还要求实际高度 >= 下限（540p 允许 576）。
// 任何无法确认的情况都失败（fail-closed），不能用于替换已有成品。
func ValidateArtifactQuality(path, quality string) error {
	return ValidateArtifactQualityWithDeclaredHeight(path, quality, 0)
}

// ValidateArtifactQualityWithDeclaredHeight 在显式档位校验时接受上游自己声明的更低高度：
// 上游把 720p HEVC 标成 1080p 时，声明 height=720，则下限放宽到 720p，真实 720p 通过、
// 360p 仍拒绝；声明缺失/0 或声明不低于名义高度时仍走原来的严格下限。
func ValidateArtifactQualityWithDeclaredHeight(path, quality string, declaredHeight int) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("成品文件不存在或不可读: %w", err)
	}
	if st.IsDir() {
		return errors.New("成品路径是目录，已拒绝缓存")
	}
	if st.Size() < 16 {
		return fmt.Errorf("成品文件过小（%d 字节），已拒绝缓存", st.Size())
	}
	if !validMP4File(path) {
		return errors.New("成品文件损坏或不是完整 MP4，已拒绝缓存")
	}
	info := ProbeVideoInfo(path)
	if !info.HasVideo || info.Width <= 0 || info.Height <= 0 {
		return errors.New("成品缺少可解析的视频轨，已拒绝缓存")
	}
	return validateArtifactQuality(path, quality, declaredHeight)
}

// ValidateArtifactPath 是只读缓存/历史文件的宽容校验入口：按文件名里的显式档位
// 校验实际高度；无档位标签的自动档历史文件只做 MP4 结构校验，不用于 FinalizeArtifact。
func ValidateArtifactPath(path string) error {
	return ValidateArtifactPathWithDeclaredHeight(path, 0)
}

// ValidateArtifactPathWithDeclaredHeight 与 ValidateArtifactPath 相同，但允许调用方
// 传入上游为该档位声明的视频高度（用于缓存命中时放行上游自己标错档的成品）。
func ValidateArtifactPathWithDeclaredHeight(path string, declaredHeight int) error {
	if !validMP4File(path) {
		return errors.New("成品文件损坏或不是完整 MP4，已拒绝缓存")
	}
	return validateArtifactQuality(path, ArtifactQualityLabel(path), declaredHeight)
}

// effectiveArtifactFloor 计算显式档位的实际高度下限：仅当上游声明了正高度且低于
// 标签名义高度时放宽到声明高度；其余情况保持原名义下限（Item 89 防假画质）。
func effectiveArtifactFloor(quality string, declaredHeight int) int {
	floor := QualityHeight(quality)
	if floor <= 0 {
		return 0
	}
	if declaredHeight > 0 && declaredHeight < floor {
		return declaredHeight
	}
	return floor
}

// validateArtifactQuality 校验显式数字档位下限；显式档位下无视频轨或宽高无法解析时
// 必须失败（fail-closed），不能把损坏文件当作合法。无标签/自动档返回 nil，仅保留给
// ValidateArtifactPath 这类只读历史入口，写成品路径必须走 ValidateArtifactQuality。
func validateArtifactQuality(path, quality string, declaredHeight int) error {
	nominal := QualityHeight(quality)
	if nominal <= 0 {
		return nil
	}
	floor := effectiveArtifactFloor(quality, declaredHeight)
	info := ProbeVideoInfo(path)
	if !info.HasVideo || info.Width <= 0 || info.Height <= 0 {
		return errors.New("成品缺少可解析的视频轨，无法确认清晰度，已拒绝缓存")
	}
	if info.Height < floor {
		if declaredHeight > 0 && declaredHeight < nominal {
			return fmt.Errorf("片源清晰度与所选 %s 不一致（上游声明 %dp、实际 %dp），已拒绝缓存", strings.TrimSpace(quality), declaredHeight, info.Height)
		}
		return fmt.Errorf("片源清晰度与所选 %s 不一致（实际 %dp），已拒绝缓存", strings.TrimSpace(quality), info.Height)
	}
	if declaredHeight > 0 && declaredHeight < nominal {
		log.Printf("短剧成品 %s：上游 %s 档声明/实际 %dp（声明高度 %dp），按上游声明放行", filepath.Base(path), strings.TrimSpace(quality), info.Height, declaredHeight)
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
	return FinalizeArtifactWithDeclaredHeight(tmp, out, quality, 0)
}

// FinalizeArtifactWithDeclaredHeight 与 FinalizeArtifact 相同，但允许传入上游声明的
// 视频高度，使上游自标错档（如 1080p 标签、声明 720p）的成品在落盘/替换时不被误拒。
func FinalizeArtifactWithDeclaredHeight(tmp, out, quality string, declaredHeight int) error {
	if strings.TrimSpace(quality) == "" {
		quality = ArtifactQualityLabel(out)
	}
	if err := ValidateArtifactQualityWithDeclaredHeight(tmp, quality, declaredHeight); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return replaceArtifact(tmp, out, declaredHeight)
}

func replaceArtifact(tmp, out string, declaredHeight int) error {
	if _, err := os.Stat(out); err == nil {
		if verr := ValidateArtifactQualityWithDeclaredHeight(out, ArtifactQualityLabel(out), declaredHeight); verr != nil {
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
