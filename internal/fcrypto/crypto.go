// Package fcrypto 番茄 APP 接口用到的密码学原语与请求签名（x-argus / x-ladon）。
// 从 fanqie-desktop 的 crypto.rs（Rust）逐位移植，算法细节（含各处常量）必须一致。
package fcrypto

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	crand "crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	mrand "math/rand"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	aid           = "1967"
	licenseID     = "1611921764"
	sdkVersion    = "v04.04.05-ov-android"
	sdkVersionInt = 134744640
	callType      = 738
)

var signKey = [32]byte{
	0xac, 0x1a, 0xda, 0xae, 0x95, 0xa7, 0xaf, 0x94, 0xa5, 0x11, 0x4a, 0xb3, 0xb3, 0xa9, 0x7d, 0xd8,
	0x00, 0x50, 0xaa, 0x0a, 0x39, 0x31, 0x4c, 0x40, 0x52, 0x8c, 0xae, 0xc9, 0x52, 0x56, 0xc2, 0x8c,
}

// SharedKey 预留共享密钥（与 Rust 版一致保留）
var sharedKey = [16]byte{172, 37, 198, 125, 221, 143, 56, 193, 179, 122, 35, 72, 130, 142, 34, 46}

const fixedStringB64 = "TdTC5rgxYgkOUrPHpnM7pByyRiuCmrWKGWs521cXdST0m69/COjWjSanLjfBqVovHwWlGJKu8pSXMrYqOKrdWA=="

var (
	lowRand     = [2]byte{0xF2, 0x81}
	highRand    = [2]byte{0x61, 0x6F}
	xorPrefix   = [8]byte{0xF2, 0xF7, 0xFC, 0xFF, 0xF2, 0xF7, 0xFC, 0xFF}
	argusHeader = [9]byte{0xA6, 0x6E, 0xAD, 0x9F, 0x77, 0x01, 0xD0, 0x0C, 0x18}
)

// Header 一个请求头
type Header struct {
	Name  string
	Value string
}

func md5Sum(data []byte) [16]byte { return md5.Sum(data) }

// MD5Hex 小写 hex 的 MD5
func MD5Hex(data []byte) string {
	s := md5Sum(data)
	return hex.EncodeToString(s[:])
}

// SHA512Sum SHA-512
func SHA512Sum(data []byte) [64]byte { return sha512.Sum512(data) }

// AESCBCEncrypt AES-128-CBC，PKCS7 风格填充（长度恰为 16 倍数时补满一块）
func AESCBCEncrypt(key, iv, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("AES 参数错误：%w", err)
	}
	pad := 16 - len(data)%16
	buf := make([]byte, 0, len(data)+pad)
	buf = append(buf, data...)
	for i := 0; i < pad; i++ {
		buf = append(buf, byte(pad))
	}
	out := make([]byte, len(buf))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, buf)
	return out, nil
}

// AESCBCDecrypt 解密后按末字节去填充；填充超长时沿用原实现的宽松行为（截到 0）
func AESCBCDecrypt(key, iv, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("AES 参数错误：%w", err)
	}
	if len(data) == 0 || len(data)%16 != 0 {
		return nil, errors.New("AES 解密失败：数据长度不是块大小整数倍")
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	if len(out) > 0 {
		pad := int(out[len(out)-1])
		keep := len(out) - pad
		if keep < 0 {
			keep = 0
		}
		out = out[:keep]
	}
	return out, nil
}

func p0(x uint32) uint32 { return x ^ bits.RotateLeft32(x, 9) ^ bits.RotateLeft32(x, 17) }
func p1(x uint32) uint32 { return x ^ bits.RotateLeft32(x, 15) ^ bits.RotateLeft32(x, 23) }

// SM3 国密哈希（GB/T 32905-2016）
func SM3(data []byte) [32]byte {
	bitLen := uint64(len(data)) * 8
	msg := make([]byte, 0, len(data)+72)
	msg = append(msg, data...)
	msg = append(msg, 0x80)
	for len(msg)%64 != 56 {
		msg = append(msg, 0)
	}
	var lenBytes [8]byte
	binary.BigEndian.PutUint64(lenBytes[:], bitLen)
	msg = append(msg, lenBytes[:]...)

	state := [8]uint32{
		0x7380166F, 0x4914B2B9, 0x172442D7, 0xDA8A0600,
		0xA96F30BC, 0x163138AA, 0xE38DEE4D, 0xB0FB0E4E,
	}
	var w [68]uint32
	for block := 0; block < len(msg); block += 64 {
		chunk := msg[block : block+64]
		for i := 0; i < 16; i++ {
			w[i] = binary.BigEndian.Uint32(chunk[i*4 : i*4+4])
		}
		for i := 16; i < 68; i++ {
			w[i] = p1(w[i-16]^w[i-9]^bits.RotateLeft32(w[i-3], 15)) ^ bits.RotateLeft32(w[i-13], 7) ^ w[i-6]
		}
		a, b, c, d, e, f, g, h := state[0], state[1], state[2], state[3], state[4], state[5], state[6], state[7]
		for i := 0; i < 64; i++ {
			t := uint32(0x7A879D8A)
			if i <= 15 {
				t = 0x79CC4519
			}
			ss1 := bits.RotateLeft32(bits.RotateLeft32(a, 12)+e+bits.RotateLeft32(t, i%32), 7)
			ss2 := ss1 ^ bits.RotateLeft32(a, 12)
			var ff, gg uint32
			if i <= 15 {
				ff, gg = a^b^c, e^f^g
			} else {
				ff, gg = (a&b)|(a&c)|(b&c), (e&f)|(^e&g)
			}
			tt1 := ff + d + ss2 + (w[i] ^ w[i+4])
			tt2 := gg + h + ss1 + w[i]
			d = c
			c = bits.RotateLeft32(b, 9)
			b = a
			a = tt1
			h = g
			g = bits.RotateLeft32(f, 19)
			f = e
			e = p0(tt2)
		}
		final := [8]uint32{a, b, c, d, e, f, g, h}
		for i := range state {
			state[i] ^= final[i]
		}
	}
	var out [32]byte
	for i, v := range state {
		binary.BigEndian.PutUint32(out[i*4:], v)
	}
	return out
}

func sm3Prefix6(data []byte) [6]byte {
	sum := SM3(data)
	var out [6]byte
	copy(out[:], sum[:6])
	return out
}

// ------------------------------------------------------------------ Simon-4-72（64 位分组）

func simonKeyExpand(key [4]uint64) [72]uint64 {
	const z4 uint64 = 0x3DC94C3A046D678B
	var k [72]uint64
	copy(k[:], key[:])
	for i := 4; i < 72; i++ {
		tmp := bits.RotateLeft64(k[i-1], 61) // Go1.22 无 RotateRight64：rot_right(3)=rot_left(61)
		tmp ^= k[i-3]
		tmp ^= bits.RotateLeft64(tmp, 63)
		bit := (z4 >> uint((i-4)%62)) & 1
		k[i] = ^k[i-4] ^ tmp ^ bit ^ 3
	}
	return k
}

func simonEncrypt(pt [2]uint64, key [4]uint64) [2]uint64 {
	k := simonKeyExpand(key)
	x, y := pt[0], pt[1]
	for i := 0; i < 72; i++ {
		tmp := y
		f := bits.RotateLeft64(y, 1) & bits.RotateLeft64(y, 8)
		y = x ^ f ^ bits.RotateLeft64(y, 2) ^ k[i]
		x = tmp
	}
	return [2]uint64{x, y}
}

// ------------------------------------------------------------------ SPECK-64

func le64(buf []byte, off int) uint64 { return binary.LittleEndian.Uint64(buf[off:]) }

func speckKeySchedule(key []byte) []uint64 {
	ks := []uint64{le64(key, 0)}
	var ls []uint64
	for i := 1; i < len(key)/8; i++ {
		ls = append(ls, le64(key, i*8))
	}
	for x := 0; x < 33; x++ {
		rsX := bits.RotateLeft64(ls[x], 56)
		newX := uint64(x) ^ (rsX + ks[x])
		lsY := bits.RotateLeft64(ks[x], 3)
		ls = append(ls, newX)
		ks = append(ks, newX^lsY)
	}
	return ks
}

func speckEncrypt(key, plaintext []byte) []byte {
	pad := 16 - len(plaintext)%16
	padded := make([]byte, 0, len(plaintext)+pad)
	padded = append(padded, plaintext...)
	for i := 0; i < pad; i++ {
		padded = append(padded, byte(pad))
	}
	ks := speckKeySchedule(key)
	out := make([]byte, 0, len(padded))
	var b [8]byte
	for c := 0; c < len(padded); c += 16 {
		chunk := padded[c : c+16]
		y, x := le64(chunk, 0), le64(chunk, 8)
		for _, k := range ks {
			x = k ^ (bits.RotateLeft64(x, 56) + y)
			y = x ^ bits.RotateLeft64(y, 3)
		}
		binary.LittleEndian.PutUint64(b[:], y)
		out = append(out, b[:]...)
		binary.LittleEndian.PutUint64(b[:], x)
		out = append(out, b[:]...)
	}
	return out
}

// ------------------------------------------------------------------ Protobuf（只用 varint 和定长字段）

type pb struct{ buf []byte }

func (p *pb) rawVarint(v uint64) {
	for v >= 0x80 {
		p.buf = append(p.buf, byte(v&0x7F)|0x80)
		v >>= 7
	}
	p.buf = append(p.buf, byte(v))
}

func (p *pb) varint(field, v uint64) {
	p.rawVarint(field * 8)
	p.rawVarint(v)
}

func (p *pb) bytesF(field uint64, data []byte) {
	p.rawVarint(field*8 + 2)
	p.rawVarint(uint64(len(data)))
	p.buf = append(p.buf, data...)
}

func (p *pb) strF(field uint64, s string) { p.bytesF(field, []byte(s)) }

func (p *pb) message(field uint64, build func(*pb)) {
	var sub pb
	build(&sub)
	p.bytesF(field, sub.buf)
}

// ------------------------------------------------------------------ 签名

func getArgus(query, xssStub string, timestamp uint64, randInt uint32) (string, error) {
	deviceID, versionName := "", ""
	for _, part := range strings.Split(query, "&") {
		if !strings.Contains(part, "=") {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		switch kv[0] {
		case "device_id":
			deviceID = kv[1]
		case "version_name":
			versionName = kv[1]
		}
	}

	var bodyHash [6]byte
	if xssStub == "" {
		bodyHash = sm3Prefix6(make([]byte, 16))
	} else {
		head := xssStub
		if len(head) > 32 {
			head = head[:32]
		}
		dec, err := hex.DecodeString(head)
		if err != nil {
			dec = nil
		}
		bodyHash = sm3Prefix6(dec)
	}
	var queryHash [6]byte
	if query == "" {
		queryHash = sm3Prefix6(make([]byte, 16))
	} else {
		queryHash = sm3Prefix6([]byte(query))
	}

	var p pb
	p.varint(1, 0x20200929*2)
	p.varint(2, 2)
	p.varint(3, uint64(randInt))
	p.strF(4, aid)
	p.strF(5, deviceID)
	p.strF(6, licenseID)
	p.strF(7, versionName)
	p.strF(8, sdkVersion)
	p.varint(9, sdkVersionInt)
	p.bytesF(10, make([]byte, 8))
	p.varint(11, 0)
	p.varint(12, timestamp*2)
	p.bytesF(13, bodyHash[:])
	p.bytesF(14, queryHash[:])
	p.message(15, func(s *pb) {
		s.varint(1, 1)
		s.varint(2, 1)
		s.varint(3, 1)
		s.varint(7, 3348294860)
	})
	p.strF(16, "")
	p.strF(20, "none")
	p.varint(21, callType)
	p.message(23, func(s *pb) {
		s.strF(1, "NX551J")
		s.varint(2, 8196)
		s.varint(4, 2162219008)
	})
	p.varint(25, 2)

	protobuf := p.buf
	pbPad := 16 - len(protobuf)%16
	for i := 0; i < pbPad; i++ {
		protobuf = append(protobuf, byte(pbPad))
	}

	seed := make([]byte, 0, 66)
	seed = append(seed, signKey[:]...)
	seed = append(seed, lowRand[:]...)
	seed = append(seed, highRand[:]...)
	seed = append(seed, signKey[:]...)
	digest := SM3(seed)
	key := [4]uint64{le64(digest[:], 0), le64(digest[:], 8), le64(digest[:], 16), le64(digest[:], 24)}

	data := make([]byte, 0, len(protobuf)+16)
	data = append(data, xorPrefix[:]...)
	var b [8]byte
	for c := 0; c < len(protobuf); c += 16 {
		chunk := protobuf[c : c+16]
		lohi := simonEncrypt([2]uint64{le64(chunk, 0), le64(chunk, 8)}, key)
		binary.LittleEndian.PutUint64(b[:], lohi[0])
		data = append(data, b[:]...)
		binary.LittleEndian.PutUint64(b[:], lohi[1])
		data = append(data, b[:]...)
	}
	for i := 8; i < len(data); i++ {
		data[i] ^= data[i%8]
	}
	for i, j := 0, len(data)-1; i < j; i, j = i+1, j-1 {
		data[i], data[j] = data[j], data[i]
	}

	plaintext := make([]byte, 0, len(data)+11)
	plaintext = append(plaintext, argusHeader[:]...)
	plaintext = append(plaintext, data...)
	plaintext = append(plaintext, highRand[:]...)

	k := md5Sum(signKey[:16])
	iv := md5Sum(signKey[16:])
	ciphertext, err := AESCBCEncrypt(k[:], iv[:], plaintext)
	if err != nil {
		// 固定长度的 key/iv 理论上不会出错；真出错也不该 panic 整个进程
		return "", fmt.Errorf("getArgus AES-CBC 加密失败: %w", err)
	}
	out := make([]byte, 0, len(ciphertext)+2)
	out = append(out, lowRand[:]...)
	out = append(out, ciphertext...)
	return base64Encode(out), nil
}

func getLadon(timestamp uint64, rand4 [4]byte) string {
	plaintext := fmt.Sprintf("%d-%s-%s", timestamp, licenseID, aid)
	seed := make([]byte, 0, 8)
	seed = append(seed, rand4[:]...)
	seed = append(seed, aid...)
	key := MD5Hex(seed)
	out := make([]byte, 0, 24)
	out = append(out, rand4[:]...)
	out = append(out, speckEncrypt([]byte(key), []byte(plaintext))...)
	return base64Encode(out)
}

func base64Encode(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// Base64Decode 标准 base64，失败返回错误
func Base64Decode(s string) ([]byte, error) {
	out, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("base64 解码失败：%w", err)
	}
	return out, nil
}

// SignRequestWith 对一个请求签名，返回要附加的请求头。body 非 nil 时一并参与 X-SS-STUB
// （注意：空 body 的 POST 要传 []byte{} 而不是 nil，语义与 Rust 的 Some/None 对齐）。
func SignRequestWith(rawURL string, body []byte, nowMs uint64, randInt uint32, rand4 [4]byte) ([]Header, error) {
	var rawQuery string
	if u, err := url.Parse(rawURL); err == nil {
		rawQuery = u.RawQuery
	}
	xssStub := ""
	if body != nil {
		xssStub = MD5Hex(body)
	}
	ts := nowMs / 1000
	argus, err := getArgus(rawQuery, xssStub, ts, randInt)
	if err != nil {
		return nil, err
	}
	headers := []Header{
		{"x-argus", argus},
		{"x-ladon", getLadon(ts, rand4)},
		{"x-khronos", strconv.FormatUint(ts, 10)},
		{"x-ss-req-ticket", strconv.FormatUint(nowMs, 10)},
	}
	if body != nil {
		headers = append(headers, Header{"X-SS-STUB", xssStub})
	}
	return headers, nil
}

// SignRequest 用当前时间和随机数签名
func SignRequest(rawURL string, body []byte) ([]Header, error) {
	nowMs := uint64(time.Now().UnixMilli())
	var rand4 [4]byte
	_, _ = crand.Read(rand4[:])
	return SignRequestWith(rawURL, body, nowMs, uint32(mrand.Int63n(0x7FFFFFFF)), rand4)
}

// ------------------------------------------------------------------ TTEncrypt（设备注册请求体）

// TTEncrypt 加密设备注册请求体：随机 32 字节 + gzip + AES-CBC
func TTEncrypt(data []byte) ([]byte, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	decoded, err := Base64Decode(fixedStringB64)
	if err != nil {
		return nil, err
	}
	seedArr := SHA512Sum(random)
	seed := append(seedArr[:], decoded...)
	hash := sha512.Sum512(seed)
	key, iv := hash[:16], hash[16:32]

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(data); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	compressed := gzBuf.Bytes()

	plainArr := sha512.Sum512(compressed)
	plain := append(plainArr[:], compressed...)
	encrypted, err := AESCBCEncrypt(key, iv, plain)
	if err != nil {
		return nil, err
	}

	out := []byte{116, 99, 5, 16, 0, 0}
	out = append(out, random...)
	out = append(out, encrypted...)
	return out, nil
}
