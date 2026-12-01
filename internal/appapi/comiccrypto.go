package appapi

// 漫画图片解密。
//
// 番茄自有漫画（comic_book_type 有值的那批）章节 JSON 顶层带两个字段：
//
//	"encrypt": true,
//	"encrypt_key": "<64 个 hex 字符，即 32 字节密钥>"
//
// 图片地址（picInfos[].picUrl）返回的**不是图片**，而是 AES-256-GCM 密文
// （Content-Type: application/octet-stream）。布局实测为：
//
//	[0:12]    nonce
//	[12:N-16] 密文
//	[N-16:N]  GCM tag
//
// key = hex.DecodeString(encrypt_key)（64 个 hex 字符 = 32 字节）。
// 解密后是标准 JPEG（ff d8 ff）。实测 4 张图全部可解，无填充、无额外头。
//
// 注意 enc 字段名在正文里写作 "encrypt_algorithm":"aes-256-gcm"（老接口形态），
// 两种写法都认。

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"strings"
)

// gcmTagSize AES-GCM 认证标签长度
const gcmTagSize = 16

// gcmNonceSize AES-GCM 标准 nonce 长度
const gcmNonceSize = 12

// DecryptComicImage 用章节密钥解一张漫画图。
//
// keyHex 为空或格式不对时原样返回（当作已解密处理，图片域兼容老数据）。
func DecryptComicImage(keyHex string, body []byte) ([]byte, error) {
	if len(body) == 0 {
		return nil, errors.New("图片内容为空")
	}
	key, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil || len(key) != 32 {
		return nil, errors.New("加密密钥无效")
	}
	if len(body) <= gcmNonceSize+gcmTagSize {
		return nil, errors.New("密文长度不足")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, gcmNonceSize)
	if err != nil {
		return nil, err
	}
	nonce := body[:gcmNonceSize]
	sealed := body[gcmNonceSize:]
	out, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ImageMagic 猜测图片 MIME：返回 content-type 与是否认得。
//
// 落盘的是解密后的明文，网关按这个吐 Content-Type（原先硬编码 image/jpeg，
// 遇到 PNG 会让浏览器解码失败）。
func ImageMagic(body []byte) (string, bool) {
	if len(body) < 12 {
		return "", false
	}
	switch {
	case body[0] == 0xFF && body[1] == 0xD8 && body[2] == 0xFF:
		return "image/jpeg", true
	case body[0] == 0x89 && body[1] == 'P' && body[2] == 'N' && body[3] == 'G':
		return "image/png", true
	case body[0] == 'G' && body[1] == 'I' && body[2] == 'F':
		return "image/gif", true
	case body[0] == 'R' && body[1] == 'I' && body[2] == 'F' && body[3] == 'F' &&
		body[8] == 'W' && body[9] == 'E' && body[10] == 'B' && body[11] == 'P':
		return "image/webp", true
	}
	return "", false
}

// LooksLikeImage 判断一段字节是不是已解密的图片（用来识别老缓存里的密文）。
func LooksLikeImage(body []byte) bool {
	_, ok := ImageMagic(body)
	return ok
}
