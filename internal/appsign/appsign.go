// Package appsign implements the new Fanqie APP request signature:
// x-gorgon / x-helios / x-medusa, with x-argus and x-ladon reduced to timestamps.
// Since 2026-12 the content endpoint only accepts this scheme; the old signature
// (fcrypto.SignRequest) gets an empty 200 body from reader/full/v.
// Byte-for-byte port of fanqie-desktop appsign.rs (Rust), verified against upstream vectors.
package appsign

import (
	"crypto/md5"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

const (
	appID        = "1967"
	channelID    = "1588093228"
	gorgonSDKVer = 67503104

	medusaSignKeyHex = "8ebdfa3806ecc5cee79423e6029ed82540bc2218bb7eaef71cb691f7aa8aa2f5"
	medusaAesKeyHex  = "f1593376766ea98d34f31b057a9d5be4"
	medusaAesIvHex   = "1fe109a4125283f418de9e051a969e12"

	branch2OrdersHex = "0f0704000908030a060b050d0e010c020f05080c0009020103070e060b0a0d04060500070c000a04080f010b0d09020e060b02050403080101070a000d0c090e0d070e0f0b0208030c0509010004060a0d0902060f0b0a040807000c0503010e0c090f07060f030e020d0405010b0a000c050a090e0802040407030f01060b000b0f0408020a0700090d06010e03050c0b060a0508020c03070f0e090d0001040906080f050800040a0b030d01020c0e090d0c0604070a03030f00080105020e01000d0f090a0b0e0402080703060c0501080a0c0f0905060b000304020e070d04080f000c0f0e0d0a01060207090503040205080d0b0a0606000e0f070c09030a08040f000b01060d0c0709030e05020a070b050f00020e0108030d0c0609040d070f08050f06040b0a0e0c090002030d0c020704010b0e0e08060f09050003"
	medusaSboxB64    = "+n0Ia5xZs0sEXznQOEqRmQBnpiCf9U2Ccybu3xhmgzOAAxn72f6uqqmwUsYL83klTni0NqxdGieeiNu9PGPsSRXBMB/cuFbUbM3KCUPINaPvHvSW0vwOcnuUhNHqRVpiAj/TEoE0K91+5ijypUYTATsh9mE3KSoN7Yyvv51cuyR2D3XkU4nhmI2xmmVwT1RMWKtub4sjxAcRDLrPoKSO2AU9FLLadMPX577Wf95IFj6FkKFVt3dCIsmGUC4X+WQxLJvxbRxEaOPpqJOXyzJX6+Vxaq3AzMfF/WAdoi1Hp+JRaV56zgpBtpWP97mH4DoGEIq1+FvV8LyS/3wvwugbQOwb2r26mJEMsiuDQTRn+wrYdrVGBVlhI3WQhyrjUBVMrLF5667llUcEaPCGPVGLD8qO5LlO8hKCvA7V9+8oJc9bXelqVQLhM76T5/WtnT45JKji+hdX0HoNCDDWuKON/QeaxB5uImSX0h2wv0VmP2zd2yeApxHcpsVS+MC2yFwAc2B7oBkTqsk1SEvTpM2fmfMQREBUfin0Bh+iq6EvPPavhWI2IX9e3yAas7Tm/3KEj2UmlFp36kN4x0rMLBRrxuh0U/zUHM4xcAMYjJY4MonxOl/X+alpt2M3WMI7w3HLnpIBigtNiJu7T21v4P6lSd5WFgntnMEt7oF92XzRLkJbTcGmXepE/UVOG6E/0YnhfS+q26utWcuxzpooyeD2cDlK1/8w9d28VzsRjbLuALbmGlp8+d7EzS6Au7lMpZ+ECMZvQmzwJ+eLOpxR+2chdUExp8ogQyq3v9l68rX4jCwjg0+PYKAEEzcU4wHFY2ZcdIHfWL1okD3SszT0GZMyKdZJrg1L2AeerB4tC0C4crp2EHGo5FYdSP7lwkeR2ocmnR+Ia8CYviUJlzOjhRZef9xuVOn3qcjow3fQgivsAmKKkg4+sA8F8/GWeDiGNhg8JM8KtFPMYWWkx5TVFX5t73kiNRJqjlIGVXtGZFCV4gzt0xcDopuZ6xz8r9Rzafpf9ywev8jh8592gHFIqpStZPuJxmDDMrNN0uBE3V+oscdoIzTJbRJ/t+sVvqnReJOgDJKk10fjisJwqyZBmnmn2BSFj8BvVtCMEbkuPOKdzw7eA11GPs04Qw8zWtkaZWwiO/wwpojqN6K0jY5RnNZA7vn4hPSul+nKCkVnVwQvg1zVxcSCtqORmB9KrJaBbssbCQivGJVJfVTt+hYxOtq4ZvWl8f4QAQZ0zGPffCgl9s6yT4vlvIdpu4YhBwA25wtQWZsc6GJYGWHyvSdeuh3mmUI9DSq13Fsp8C1MU3tqc04/df9LoTUXVXI5INOw/e8C7Hd+5CvbkMEFnnrUUmskEw=="
)

var branch2SV = [64]uint32{
	0xa7aefe20, 0x7149f1d6, 0x47e4ca07, 0xe9b58f67, 0x93b924de, 0xc614d0f5, 0x38afe0ef, 0xb2bbad73,
	0xe24444c3, 0x9d3aec9b, 0xdf7b37e4, 0xd8b16d40, 0xf8ac31b8, 0x76b9a90b, 0x31d833ee, 0x953fce64,
	0x353595a4, 0x4609c13b, 0x36925008, 0x8c6d0925, 0x5df5c177, 0x1cfbf52b, 0x8a4fa7f0, 0x114ca35e,
	0x8193f984, 0x7a7a8733, 0x316ab4d5, 0x3c20cfc9, 0xa6d84453, 0x3a18500c, 0x798ec47a, 0x97a76b28,
	0x66c4ff96, 0x51716443, 0x0dd2fc3b, 0xb5696da7, 0xbbeb3ac5, 0x5c53d204, 0xd32608ce, 0x7279b9ec,
	0xf4188ecf, 0xf7d793db, 0x332cc491, 0xab76ae15, 0x9bebe727, 0x18a01384, 0x5be9f8a7, 0x5f90a754,
	0x39b663c0, 0x36673c83, 0x7c92f514, 0x9d7d94d7, 0xe2e8d9aa, 0x5f7e9ea9, 0x7abd4551, 0x569e05da,
	0x40a25632, 0x3df5a9a5, 0xbab37d80, 0x454286dc, 0x3f5d4e78, 0x03d7b75d, 0xb1fe4af7, 0xa5ab26a3,
}

var branch0IV = [6]uint32{
	0xc4a78580, 0xb3c0fd39, 0xc58c5686, 0xc9aa3ba7, 0xf5a7adf2, 0x963c2ed1,
}

var branch0TT = [64]uint32{
	0xebb64faf, 0x07aadcc2, 0xcf3187bf, 0xe01138ff, 0x6d0bfcff, 0x5a30a3be, 0xb41ad638, 0x34180eb8,
	0xf233eb6f, 0xb1a584cc, 0xccc30dc7, 0x47d1db51, 0xd55653de, 0x70a84fa1, 0x57473c12, 0xf76f0288,
	0x2c077f0a, 0xda0dcad0, 0xfbb86f6c, 0xfdc4cf00, 0x688a020d, 0xe676c6a6, 0x8cd6338b, 0x1a3c8d0e,
	0xcce8b06b, 0x6ad0ed0b, 0xa0522717, 0xdc71ac83, 0x2285db71, 0xd5b4dda6, 0x736f8650, 0x6560306c,
	0x617ce2a6, 0xe423417e, 0x0a40e143, 0x544e4032, 0x88dffb2a, 0x716c1ae0, 0x4c467a88, 0x05b23bb3,
	0xe1d0b866, 0xbaa3dcb8, 0xae3374d3, 0xc3381a50, 0x1702f75b, 0xfe6da368, 0xf0b4cf48, 0x4e0ffbb8,
	0x72aad10d, 0x26c53a3d, 0xf2bce0f6, 0xb4557581, 0x4a257fdd, 0x8c3182a2, 0xab0b3b86, 0x3d5dfb14,
	0x4f103634, 0xd37b52d7, 0x444eff16, 0xeb0a33d1, 0x6ca86f6e, 0x00284ba7, 0x08387cfa, 0x5fb37586,
}

var branch0Init = [8]uint32{
	0x7aba4fc8, 0x67166507, 0x6403fa00, 0x340f512f, 0x3aab4d10, 0xb31d643a, 0xab4fabed, 0x804b3850,
}

var branch0Rounds = [6][11]uint32{
	{101, 5, 7, 6, 3, 2, 1, 0, 5, 4, 3},
	{96, 0, 6, 7, 5, 3, 2, 1, 5, 4, 4},
	{96, 7, 6, 2, 1, 4, 0, 5, 4, 3, 5},
	{99, 3, 6, 2, 4, 5, 1, 0, 0, 7, 6},
	{96, 0, 5, 6, 7, 3, 1, 2, 5, 4, 4},
	{100, 2, 0, 3, 5, 4, 6, 7, 2, 1, 5},
}

var aesCon2 = [4][4]int{
	{1, 0, 2, 3},
	{2, 0, 3, 1},
	{0, 1, 3, 2},
	{1, 0, 2, 3},
}

var aesOrder = [4][16]int{
	{0, 9, 14, 11, 4, 13, 2, 7, 8, 1, 6, 15, 12, 5, 10, 3},
	{0, 9, 14, 15, 4, 13, 2, 7, 8, 1, 6, 3, 12, 5, 10, 11},
	{0, 9, 14, 7, 4, 13, 2, 11, 8, 1, 6, 3, 12, 5, 10, 15},
	{0, 9, 14, 11, 4, 13, 2, 7, 8, 1, 6, 15, 12, 5, 10, 3},
}

var aesInitWord = [4]uint32{
	0xca025ddc, 0x823dc546, 0xc9420583, 0xc298225f,
}

var upperHex = "0123456789ABCDEF"

var medusaSboxCache []byte

func hexBytes(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func medusaSboxOnce() []byte {
	if len(medusaSboxCache) == 0 {
		dec, err := base64.StdEncoding.DecodeString(medusaSboxB64)
		if err != nil {
			panic(err)
		}
		medusaSboxCache = dec
	}
	return medusaSboxCache
}

func le32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func be32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func le64v(b []byte, off int) uint64 { return binary.LittleEndian.Uint64(b[off:]) }

func concat(parts ...[]byte) []byte {
	total := 0
	for _, p := range parts {
		total += len(p)
	}
	out := make([]byte, 0, total)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func concat3(a, b, c []byte) []byte { return concat(a, b, c) }

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ------------------------------------------------------------------ SM3 (GB/T 32905-2016)

func sm3Sum(data []byte) []byte {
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
			w[i] = p1sm3(w[i-16]^w[i-9]^bits.RotateLeft32(w[i-3], 15)) ^ bits.RotateLeft32(w[i-13], 7) ^ w[i-6]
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
			e = p0sm3(tt2)
		}
		final := [8]uint32{a, b, c, d, e, f, g, h}
		for i := range state {
			state[i] ^= final[i]
		}
	}
	out := make([]byte, 32)
	for i, v := range state {
		binary.BigEndian.PutUint32(out[i*4:], v)
	}
	return out
}

func p0sm3(x uint32) uint32 { return x ^ bits.RotateLeft32(x, 9) ^ bits.RotateLeft32(x, 17) }
func p1sm3(x uint32) uint32 { return x ^ bits.RotateLeft32(x, 15) ^ bits.RotateLeft32(x, 23) }

// ------------------------------------------------------------------ entropy
type Entropy struct {
	EnvLaunch     int64
	EnvPID        int64
	NowSecs       int64
	MessageRandom uint32
	Random        uint32
	PackedRandom  uint32
	GorgonRandom  uint32
	HeliosRandom  uint32
}

func Draw(nowMs uint64) Entropy {
	var b [16]byte
	_, _ = crand.Read(b[:])
	u32At := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i:]) }
	n := binary.LittleEndian.Uint64(b[:8])
	return Entropy{
		EnvLaunch:     100 + int64(n%21),
		EnvPID:        10001 + int64(binary.LittleEndian.Uint16(b[8:10])%2000),
		NowSecs:       int64(nowMs / 1000),
		MessageRandom: u32At(0),
		Random:        u32At(4),
		PackedRandom:  u32At(8),
		GorgonRandom:  uint32(binary.LittleEndian.Uint16(b[12:14])),
		HeliosRandom:  u32At(12),
	}
}

// ------------------------------------------------------------------ query encoding
func encodeComponent(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("-_.!~*'()", c) >= 0 {
			out = append(out, c)
		} else {
			out = append(out, '%', upperHex[c>>4], upperHex[c&0xF])
		}
	}
	return string(out)
}

func encodeQuery(pairs [][2]string) string {
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, encodeComponent(p[0])+"="+encodeComponent(p[1]))
	}
	return strings.Join(parts, "&")
}

// ------------------------------------------------------------------ helpers
func getIV(iv uint32, data []byte) uint32 {
	for i, b := range data {
		if i&1 == 0 {
			iv = (iv >> 4) ^ iv ^ ((iv << 6) & 0xFFFFFFFF) ^ uint32(b)
		} else {
			iv = ^(((iv >> 7) ^ iv) ^ (uint32(b) | ((iv << 12) & 0xFFFFFFFF)))
		}
	}
	return iv
}

func sumMD5(data []byte) uint32 {
	check := uint32(0x20220420)
	for i, d := range data {
		if i >= 12 {
			break
		}
		var temp uint32
		if i&1 == 0 {
			temp = (check >> 3) ^ check
			check = uint32(d) ^ ((check << 7) & 0xFFFFFFFF)
		} else {
			temp = (check >> 5) ^ check
			check = ^(uint32(d) | ((check << 11) & 0xFFFFFFFF))
		}
		check ^= temp
	}
	return (check | 4) ^ 0x01000000
}

func branchOf(querySM3, bodyMD5, ts []byte) uint32 {
	iv := getIV(getIV(getIV(0x20230928, querySM3), bodyMD5), ts)
	low := iv & 15
	return low - ((low*171)>>9)*3
}

// ------------------------------------------------------------------ x-gorgon
func rc4Gorgon(data, key []byte) []byte {
	var s [256]byte
	for i := range s {
		s[i] = byte(i)
	}
	j := 0
	for i := 0; i < 256; i++ {
		j = (j + int(s[i]) + int(key[i%len(key)])) & 255
		s[i] = s[j]
	}
	i, jj := 0, 0
	out := make([]byte, 0, len(data))
	for _, d := range data {
		i++
		jj = (jj + int(s[i&255])) & 255
		y := s[jj]
		s[i&255] = y
		out = append(out, d^s[(int(y)*2)&255])
	}
	return out
}

func xGorgon(query string, body []byte, khronos uint32, r uint32) string {
	queryMD5 := md5.Sum([]byte(query))
	var bodyMD5 [16]byte
	if body != nil {
		bodyMD5 = md5.Sum(body)
	}
	payload := make([]byte, 0, 20)
	payload = append(payload, queryMD5[:4]...)
	payload = append(payload, bodyMD5[:4]...)
	payload = append(payload, make([]byte, 4)...)
	payload = append(payload, le32(gorgonSDKVer)...)
	payload = append(payload, be32(khronos)...)
	key := [8]byte{0x4A, 0x40, 0x16, byte(r >> 8), 0x47, 0x6C, 0x01, byte(r)}
	out := rc4Gorgon(payload, key[:])
	n := len(out)
	for i := 0; i < n; i++ {
		swapped := bits.RotateLeft8(out[i], 4)
		next := out[0]
		if i+1 < n {
			next = out[i+1]
		}
		out[i] = ^(bits.Reverse8(next^swapped) ^ 20)
	}
	result := []byte{0x84, 0x04, byte(r), byte(r >> 8), 0x40, 0x01}
	result = append(result, out...)
	return hex.EncodeToString(result)
}

// ------------------------------------------------------------------ x-helios
func diffuse(words [4]uint64) []uint64 {
	table := []uint64{words[0]}
	b0, b8 := words[0], words[1]
	queue := []uint64{words[2], words[3]}
	for i := uint64(0); i < 34; i++ {
		x8 := bits.RotateLeft64(b8, 56) + b0 ^ i
		queue = append(queue, x8)
		x8 ^= bits.RotateLeft64(b0, 3)
		table = append(table, x8)
		b0 = x8
		b8 = queue[0]
		queue = queue[1:]
	}
	return table
}

func xHelios(khronos uint32, r uint32) string {
	seed := binary.LittleEndian.AppendUint32(nil, r)
	seed = append(seed, []byte(appID)...)
	md5sum := md5.Sum(seed)
	ascii := hex.EncodeToString(md5sum[:])
	var words [4]uint64
	for i := 0; i < 4; i++ {
		words[i] = binary.LittleEndian.Uint64([]byte(ascii)[i*8 : i*8+8])
	}
	table := diffuse(words)

	text := strconv.FormatUint(uint64(khronos), 10) + "-" + channelID + "-" + appID
	textBytes := []byte(text)
	fill := byte((16 - len(textBytes)%16) % 16)
	padded := make([]byte, (len(textBytes)+16)/16*16)
	for i := range padded {
		padded[i] = fill
	}
	copy(padded, textBytes)

	out := binary.LittleEndian.AppendUint32(nil, r)
	for off := 0; off < len(padded); off += 16 {
		block := padded[off : off+16]
		a := binary.LittleEndian.Uint64(block[:8])
		b := binary.LittleEndian.Uint64(block[8:])
		for _, t := range table[:34] {
			b = t ^ (a + bits.RotateLeft64(b, 56))
			a = b ^ bits.RotateLeft64(a, 3)
		}
		out = binary.LittleEndian.AppendUint64(out, a)
		out = binary.LittleEndian.AppendUint64(out, b)
	}
	return base64.StdEncoding.EncodeToString(out)
}

// ------------------------------------------------------------------ protobuf
type pbBuilder struct{ data []byte }

func newPB() *pbBuilder { return &pbBuilder{} }

func (p *pbBuilder) buf() []byte { return p.data }

func (p *pbBuilder) rawVarint(v uint64) {
	for v >= 0x80 {
		p.data = append(p.data, byte(v&0x7F)|0x80)
		v >>= 7
	}
	p.data = append(p.data, byte(v))
}

func (p *pbBuilder) varint(field uint64, v uint64) *pbBuilder {
	p.rawVarint(field * 8)
	p.rawVarint(v)
	return p
}

func (p *pbBuilder) bytes(field uint64, data []byte) *pbBuilder {
	if len(data) == 0 {
		return p
	}
	p.rawVarint(field<<3 | 2)
	p.rawVarint(uint64(len(data)))
	p.data = append(p.data, data...)
	return p
}

func (p *pbBuilder) str(field uint64, s string) *pbBuilder { p.bytes(field, []byte(s)); return p }
func (p *pbBuilder) sint(field uint64, v int64) *pbBuilder {
	p.rawVarint(field << 3)
	p.rawVarint(uint64((v << 1) ^ (v >> 63)))
	return p
}

func (p *pbBuilder) flt(field uint64, v float32) *pbBuilder {
	p.rawVarint(field<<3 | 5)
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], math.Float32bits(v))
	p.data = append(p.data, b[:]...)
	return p
}

// ------------------------------------------------------------------ medusa custom AES
func expandAES(key []byte, word int) [][4]byte {
	init := aesInitWord[word]
	bx := medusaSboxOnce()[word*256 : (word+1)*256]
	initial := make([]byte, 4)
	binary.LittleEndian.PutUint32(initial, init)
	e := make([]byte, 48)
	for i := 0; i < 16; i++ {
		e[i] = initial[i%4] ^ key[i]
	}
	rounds := uint32(8)
	for i := 4; i < 12; i++ {
		at := 4 * (i - 1)
		a := e[at]
		b := e[at+1]
		c := e[at+2]
		d := e[at+3]
		if i&3 == 0 {
			t := byte((init>>(rounds&24))&0xFF) ^ bx[b]
			b = bx[c]
			c = bx[d]
			d = bx[a]
			a = t
		}
		rounds += 2
		e[at+4] = a ^ e[at-12]
		e[at+5] = b ^ e[at-11]
		e[at+6] = c ^ e[at-10]
		e[at+7] = d ^ e[at-9]
	}
	out := make([][4]byte, 12)
	for i := 0; i < 12; i++ {
		out[i] = [4]byte{e[i*4], e[i*4+1], e[i*4+2], e[i*4+3]}
	}
	return out
}

type aesState [4][4]byte

func addCon(state *aesState, keys [][4]byte, con2 [4]int) {
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			state[i][j] ^= keys[i][con2[j]]
		}
	}
}

func aesSub(bx []byte, state *aesState, con2 [4]int) {
	for i := range state {
		for j := range state[i] {
			state[i][j] = bx[state[i][j]]
		}
	}
	old := *state
	for i := 0; i < 4; i++ {
		state[i] = old[con2[i]]
	}
}

func aesShift(order [16]int, state *aesState) {
	flat := make([]byte, 16)
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			flat[i*4+j] = state[i][j]
		}
	}
	for i := 0; i < 16; i++ {
		state[i/4][i%4] = flat[order[i]]
	}
}

func aesShiftCon(state *aesState, con2 [4]int) {
	old := *state
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			state[i][j] = old[i][con2[j]]
		}
	}
}

func xt(x byte) byte {
	v := x << 1
	if x&128 != 0 {
		return v ^ 0x1B
	}
	return v
}

func mixColumns(s *aesState) {
	for i := 0; i < 4; i++ {
		t := s[0][i] ^ s[1][i] ^ s[2][i] ^ s[3][i]
		u := s[0][i]
		s[0][i] ^= t ^ xt(s[0][i]^s[1][i])
		s[1][i] ^= t ^ xt(s[1][i]^s[2][i])
		s[2][i] ^= t ^ xt(s[2][i]^s[3][i])
		s[3][i] ^= t ^ xt(s[3][i]^u)
	}
}

func aesBlock(bx []byte, con2 [4]int, order [16]int, keys [][4]byte, value []byte) [16]byte {
	var state aesState
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			state[i][j] = value[i*4+j]
		}
	}
	addCon(&state, keys[0:4], con2)
	for i := 1; i <= 2; i++ {
		aesSub(bx, &state, con2)
		aesShift(order, &state)
		if i == 1 {
			aesShiftCon(&state, con2)
			mixColumns(&state)
		}
		addCon(&state, keys[i*4:i*4+4], con2)
	}
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			state[i][j] ^= keys[4+i][j]
		}
	}
	var out [16]byte
	for k := 0; k < 16; k++ {
		out[k] = state[k/4][k%4]
	}
	return out
}

func medusaEncrypt(data []byte, khronos uint32) []byte {
	src := append([]byte(nil), data...)
	var plaintext [32]byte
	for i := 0; i < 31; i++ {
		s := src[i*8 : i*8+8]
		plaintext[i] = (s[0]>>4)&2 | s[1]&64 | (s[2]>>2)&1 | uint8(s[3]<<3)&128 | (s[4]>>1)&4 |
			uint8(s[5]<<3)&16 | uint8(s[6]<<5)&32 | (s[7]>>4)&8
	}
	plaintext[31] = 1

	word := int(khronos & 3)
	bx := medusaSboxOnce()[word*256 : (word+1)*256]
	keys := expandAES(hexBytes(medusaAesKeyHex), word)
	previous := hexBytes(medusaAesIvHex)
	blocks := make([]byte, 0, 32)
	for _, off := range [2]int{0, 16} {
		input := make([]byte, 16)
		for i := 0; i < 16; i++ {
			input[i] = plaintext[off+i] ^ previous[i]
		}
		value := aesBlock(bx, aesCon2[word], aesOrder[word], keys, input)
		blocks = append(blocks, value[:]...)
		previous = value[:]
	}

	for i := 0; i < 31; i++ {
		at := i * 8
		k := blocks[i]
		src[at] = (src[at] & 0xDF) | ((k << 4) & 32)
		src[at+1] = (src[at+1] & 0xBF) | (k & 64)
		src[at+2] = (src[at+2] & 0xFB) | ((k << 2) & 4)
		src[at+3] = (src[at+3] & 0xEF) | ((k >> 3) & 16)
		src[at+4] = (src[at+4] & 0xF7) | ((k + k) & 8)
		src[at+5] = (src[at+5] & 0xFD) | ((k >> 3) & 2)
		src[at+6] = (src[at+6] & 0xFE) | ((k >> 5) & 1)
		src[at+7] = (src[at+7] & 0x7F) | ((k << 4) & 128)
	}
	out := []byte{blocks[31]}
	out = append(out, src...)
	return out
}

// ------------------------------------------------------------------ f13 hash
func expandWords(data []byte) []uint32 {
	di := make([]uint32, 0, 128)
	for i := 0; i+4 <= len(data); i += 4 {
		di = append(di, binary.BigEndian.Uint32(data[i:]))
	}
	di0 := di[0]
	for i := 0; i < 112; i++ {
		di1 := di[i+1]
		di14 := di[i+14]
		r1 := bits.RotateLeft32(di1, 14) ^ bits.RotateLeft32(di1, 25) ^ (di1 >> 3)
		r2 := bits.RotateLeft32(di14, 13) ^ bits.RotateLeft32(di14, 15) ^ (di14 >> 10)
		di = append(di, di0+di[i+9]+r1+r2)
		di0 = di1
	}
	return di
}

func mixRounds(s []uint32, r [11]uint32, di []uint32, tt []uint32, ivV1 uint32) []uint32 {
	idx := make([]int, 11)
	for i, v := range r {
		idx[i] = int(v)
	}
	for i := uint32(0); i < r[0]; i++ {
		base := ivV1 + i
		w := di[base&127]
		n1 := ((s[idx[3]] ^ s[idx[4]]) & s[idx[1]]) ^ s[idx[3]]
		n2 := bits.RotateLeft32(s[idx[1]], 26) ^ bits.RotateLeft32(s[idx[1]], 21) ^ bits.RotateLeft32(s[idx[1]], 7)
		n4 := w + n1 + n2 + tt[base&63] + s[idx[5]]
		n5 := bits.RotateLeft32(s[idx[2]], 30) ^ bits.RotateLeft32(s[idx[2]], 19) ^ bits.RotateLeft32(s[idx[2]], 10)
		n6 := (s[idx[2]] & s[idx[6]]) | ((s[idx[2]] | s[idx[6]]) & s[idx[7]])
		n7 := n5 + n6
		old := s[idx[9]]
		// Rust 的 s.rotate_right(1)：整段循环右移一位
		last := s[len(s)-1]
		copy(s[1:], s[:len(s)-1])
		s[0] = last
		s[idx[10]] = n7 + n4
		s[idx[8]] = old + n4
	}
	return s
}

func shiftedPad(seed []uint32, shift uint32) []byte {
	out := make([]byte, len(seed))
	for i, s := range seed {
		out[i] = byte(((s | (s << 8)) >> shift) & 255)
	}
	return out
}

func branch0F13(querySM3, bodyMD5, ts []byte, khronos uint32, ivV0 int) []byte {
	ivV1 := branch0IV[minInt(ivV0, len(branch0IV)-1)]
	countV1 := (ivV1 + khronos + 1) & 255
	countV2 := ivV1 + khronos
	tt := make([]uint32, 64)
	for i, v := range branch0TT {
		tt[i] = bits.RotateLeft32(v, int((32-countV1)&31))
	}
	n0 := (countV2 + 2) & 7
	data := concat3(querySM3, bodyMD5, ts)
	data = append(data, shiftedPad([]uint32{0xFA, 0x45, 0x61, 0xD7}, n0)...)
	data = append(data, hexBytes("00000000000001a0")...)

	di := expandWords(data)
	init := make([]uint32, 8)
	for i, v := range branch0Init {
		init[i] = bits.RotateLeft32(v, int((32-countV2)&31))
	}
	d := mixRounds(append([]uint32(nil), init...), branch0Rounds[ivV0], di, tt, ivV1)
	ret := make([]byte, 0, 24)
	for i := 0; i < 8; i++ {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], d[i]+init[i])
		ret = append(ret, b[:]...)
	}
	for i := 0; i < 16; i++ {
		ret[i] ^= ret[16+i]
	}
	out := append([]byte(nil), ret[:16]...)
	var check [4]byte
	binary.LittleEndian.PutUint32(check[:], sumMD5(ret[:16]))
	return append(out, check[:]...)
}

func md5V3Step(kind byte, a, b, c, d, m uint32, shift, k uint32) uint32 {
	var f uint32
	switch kind {
	case 0:
		f = (b & c) | (^b & d)
	case 1:
		f = (b & d) | (c & ^d)
	case 2:
		f = b ^ c ^ d
	default:
		f = c ^ (b | ^d)
	}
	return b + bits.RotateLeft32(a+f+m+k, int(shift))
}

func md5SumV3(message []byte, countV2 uint32, orders []byte, countV1 uint32) []byte {
	sv := make([]uint32, 64)
	for i, v := range branch2SV {
		sv[i] = bits.RotateLeft32(v, int((32-countV1)&31))
	}
	rot := func(v uint32, n uint32) uint32 { return bits.RotateLeft32(v, int((32-n)&31)) }
	start := [4]uint32{0x79E0F2FB, 0xC8B52570, 0xEBC2F8CD, 0x7C104D93}
	for i := range start {
		start[i] = rot(start[i], countV2)
	}
	endCount := (countV2 + 6) & 255
	end := [4]uint32{0x19BE4866, 0xE85986B4, 0xE19B326E, 0x71D1D7D4}
	for i := range end {
		end[i] = rot(end[i], endCount)
	}
	m := make([]uint32, 0, 16)
	for i := 0; i+4 <= len(message) && len(m) < 16; i += 4 {
		m = append(m, binary.LittleEndian.Uint32(message[i:]))
	}
	a, b, c, dd := start[0], start[1], start[2], start[3]
	shifts := [4][4]uint32{{7, 12, 17, 22}, {5, 9, 14, 20}, {4, 11, 16, 23}, {6, 10, 15, 21}}
	roundKinds := [4]byte{0, 1, 2, 3}
	for round := 0; round < 4; round++ {
		kind := roundKinds[round]
		for i := 0; i < 16; i++ {
			w := m[orders[round*16+i]]
			k := sv[round*16+i]
			sh := shifts[round][i&3]
			switch i & 3 {
			case 0:
				a = md5V3Step(kind, a, b, c, dd, w, sh, k)
			case 1:
				dd = md5V3Step(kind, dd, a, b, c, w, sh, k)
			case 2:
				c = md5V3Step(kind, c, dd, a, b, w, sh, k)
			default:
				b = md5V3Step(kind, b, c, dd, a, w, sh, k)
			}
		}
	}
	words := make([]byte, 0, 20)
	vals := [4]uint32{a, b, c, dd}
	for i, v := range vals {
		var b4 [4]byte
		binary.LittleEndian.PutUint32(b4[:], start[i]+v^end[i])
		words = append(words, b4[:]...)
	}
	check := sumMD5(words)
	var cb [4]byte
	binary.LittleEndian.PutUint32(cb[:], check)
	words = append(words, cb[:]...)
	return words
}

func branch2F13(iv uint32, querySM3, bodyMD5, ts []byte, khronos uint32) []byte {
	v := (iv & 13) * 86
	ivV0 := int(((v >> 15) & 255) + ((v >> 8) & 255))
	n1s := [5]uint32{0x8980F29B, 0xEB549C7F, 0xB08726DB, 0xD40CB5E6, 0xE8F559E4}
	n1 := n1s[minInt(ivV0, len(n1s)-1)]
	countV1 := (n1 + khronos + 1) & 255
	countV2 := n1 + khronos
	shift := (countV2 + 5) & 7
	data := concat3(querySM3, bodyMD5, ts)
	data = append(data, shiftedPad([]uint32{0x84, 0x96, 0x77, 0x9D, 0xD4, 0x15, 0x0B, 0xF8}, shift)...)
	data = append(data, hexBytes("a0010000")...)
	orders := hexBytes(branch2OrdersHex)
	begin := ivV0 << 6
	return md5SumV3(data, countV2, orders[begin:begin+64], countV1)
}

func hashF13(querySM3, bodyMD5, ts []byte, khronos uint32) []byte {
	iv := getIV(getIV(getIV(0x20230928, querySM3), bodyMD5), ts)
	low := iv & 15
	ivV0 := (low * 171) >> 9
	switch low - ivV0*3 {
	case 2:
		return branch2F13(iv, querySM3, bodyMD5, ts, khronos)
	case 0:
		return branch0F13(querySM3, bodyMD5, ts, khronos, int(ivV0))
	default:
		summed := concat(querySM3, bodyMD5)
		out := append([]byte(nil), querySM3[:16]...)
		out = append(out, bodyMD5...)
		var check [4]byte
		binary.LittleEndian.PutUint32(check[:], sumMD5(summed))
		return append(out, check[:]...)
	}
}

// ------------------------------------------------------------------ x-medusa
func xmxor(data, key []byte) []byte {
	n := len(data)
	e := make([]byte, n)
	for i := 0; i < n; i++ {
		at := (i * 4) & 28
		d0 := key[at]
		d1 := key[at+1]
		d2 := bits.RotateLeft8(data[i], 4) + d0
		d2 = ^d2 ^ d1
		d2 = bits.RotateLeft8(d2, 3) + d1
		d2 ^= d0
		e[n-i-1] = ^d2
	}
	last := e[n-1] ^ e[n-2]
	first := e[0]
	e[0] = ^last + first
	e[1] = (e[0] ^ e[n-1] ^ 254) + e[1]
	shifted := bits.RotateLeft8(e[1], 3)
	fix2 := last - first ^ (shifted ^ 2)
	e[2] = e[2] + fix2
	for i := 0; i < n-4; i++ {
		temp := bits.RotateLeft8(e[i+2], 3) ^ e[i+1] ^ byte(i+3)
		e[i+3] = ^temp + e[i+3]
	}
	e[n-1] ^= e[n-2]
	sum := uint32(0)
	for _, v := range e[1:] {
		sum += uint32(v)
	}
	e[0] = (e[0] ^ e[1]) + byte(sum)
	return e
}

func deviceProto(deviceID string) []byte {
	t := int64(1728388016635)
	p := &pbBuilder{}
	p.sint(1, 1)
	p.sint(2, 2)
	p.str(3, appID)
	p.str(4, deviceID)
	p.str(5, "Ai6svO3PyrwDOUSmO6ZcResxu")
	p.str(6, "!noperm!")
	p.sint(7, -888888)
	p.sint(8, -888888)
	p.sint(9, 3)
	p.sint(10, -888888)
	p.str(11, "!notset!")
	p.str(12, "Asia/Shanghai,8")
	p.str(13, "zh_CN")
	p.sint(14, 4)
	p.flt(16, 255.24993896484375)
	p.flt(17, 35.58599090576172)
	p.flt(18, 3.467449188232422)
	p.flt(19, 3.467449188232422)
	p.flt(20, 255.1754913330078)
	p.flt(21, 42.17544174194336)
	p.str(22, "16")
	p.sint(23, 41)
	p.sint(24, 36)
	p.sint(25, t)
	p.sint(26, t)
	p.sint(27, t)
	p.sint(28, t+2)
	p.sint(29, -1)
	p.str(30, "25053RT47C")
	p.str(31, "Redmi")
	p.str(32, "25053RT47C")
	p.str(33, "25053RT47C")
	p.str(34, "Xiaomi")
	p.str(35, "Redmi")
	p.str(36, "Redmi")
	p.sint(38, 31)
	return p.data
}

func xMedusa(query string, body []byte, khronos uint32, deviceID, versionName string, ent *Entropy) string {
	var bodyMD5 [16]byte
	if body != nil {
		bodyMD5 = md5.Sum(body)
	}
	querySM3 := sm3Sum([]byte(query))
	ts := le32(khronos)
	qbt := hashF13(querySM3, bodyMD5[:], ts, khronos)
	check := uint32(querySM3[0]&63)<<14 | 0x18000001 | uint32(qbt[0]&63)<<8

	nested := newPB().sint(1, 111).sint(2, 10).sint(3, 694367).sint(5, 586952199).buf()
	nested13 := newPB().sint(1, ent.NowSecs).sint(2, -2).sint(4, 200).buf()
	env := newPB().
		sint(1, ent.EnvLaunch).
		sint(2, 146331399).
		sint(3, 146331396).
		sint(5, 7).
		str(6, "v04.06.04.03-bugfix").
		sint(7, ent.EnvPID).
		bytes(12, deviceProto(deviceID)).
		bytes(13, nested13).
		str(14, versionName).
		buf()

	queryHash := sm3Sum(concat([]byte(query), bodyMD5[:], []byte("none")))
	fixed1 := hexBytes("f7e85ffad7d7dc3bd62ac87057cf6118")
	fixed2 := hexBytes("4001000000000000")
	message := newPB().
		bytes(1, fixed1).
		sint(2, 3).
		sint(3, int64(ent.MessageRandom)).
		str(4, appID).
		str(5, deviceID).
		str(6, channelID).
		str(7, versionName).
		str(8, "v04.06.04-ml-android").
		sint(9, 67503104).
		bytes(10, fixed2).
		sint(12, int64(khronos)).
		bytes(13, qbt).
		bytes(14, querySM3[:6]).
		bytes(15, nested).
		str(16, "AXYQOS6n2m60x1fVZHIrH3iol").
		sint(17, int64(khronos)).
		bytes(19, queryHash).
		str(20, "none").
		sint(21, 312).
		bytes(23, env).
		str(24, `{"cmr":16777216,"cmr2":16777216,"un_h":1879194040,"vpn":0,"kd":0,"fkd":3672518972,"pd":-1872573247,"dyn":"","do":0,"tk":true}`).
		buf()

	r := ent.Random
	signKey := hexBytes(medusaSignKeyHex)
	h := sm3Sum(concat(signKey, le32(r), signKey))
	d1 := byte((r >> 16) & 255)
	seedU := ^((((uint32(d1) << 11) | (r >> 24)) ^ (uint32(d1) >> 5)) ^ uint32(d1))
	seedLE := le32(seedU)

	transformed := append([]byte(nil), fixed2...)
	transformed = append(transformed, xmxor(message, h)...)
	for i, j := 0, len(transformed)-1; i < j; i, j = i+1, j-1 {
		transformed[i], transformed[j] = transformed[j], transformed[i]
	}
	for i, v := range transformed {
		transformed[i] = v ^ seedLE[3-(i&3)]
	}

	packed := []byte{0x35}
	packed = binary.LittleEndian.AppendUint32(packed, ent.PackedRandom)
	var chk [4]byte
	binary.LittleEndian.PutUint32(chk[:], check)
	packed = append(packed, chk[:]...)
	packed = append(packed, transformed...)
	packed = append(packed, byte(r>>16), byte(r>>24))
	encrypted := medusaEncrypt(packed, khronos)

	version := hexBytes("03000000f7e85ffad7d7dc3bd62ac87057cf6118")
	out := make([]byte, 0, len(version)+4+len(encrypted))
	for i := 0; i+4 <= len(version); i += 4 {
		v := binary.LittleEndian.Uint32(version[i:]) ^ khronos
		out = binary.LittleEndian.AppendUint32(out, v)
	}
	out = append(out, byte(r), byte(r>>8), 0, 1)
	out = append(out, encrypted...)
	return base64.StdEncoding.EncodeToString(out)
}

// ------------------------------------------------------------------ assembly
type Signed struct {
	Query   string
	Headers [][2]string
}

func SignWith(pairs [][2]string, nowMs uint64, deviceID, versionName string, body []byte, ent Entropy) Signed {
	var bodyMD5 [16]byte
	if body != nil {
		bodyMD5 = md5.Sum(body)
	}
	query := ""
	ticket := uint64(0)
	khronos := uint32(0)
	for offset := 0; offset < 32; offset++ {
		ticket = nowMs + uint64(offset)
		khronos = uint32(ticket / 1000)
		withTicket := append([][2]string(nil), pairs...)
		withTicket = append(withTicket, [2]string{"ts", strconv.FormatUint(uint64(khronos), 10)})
		withTicket = append(withTicket, [2]string{"_rticket", strconv.FormatUint(ticket, 10)})
		query = encodeQuery(withTicket)
		if branchOf(sm3Sum([]byte(query)), bodyMD5[:], le32(khronos)) != 1 {
			break
		}
	}
	if ent.NowSecs == 0 {
		ent.NowSecs = int64(khronos)
	}

	headers := [][2]string{
		{"Accept", "application/json; charset=utf-8,application/x-protobuf"},
		{"x-xs-from-web", "0"},
		{"x-ss-req-ticket", strconv.FormatUint(ticket, 10)},
		{"x-tt-request-tag", "t=0;n=0"},
		{"sdk-version", "2"},
		{"passport-sdk-version", "50561"},
		{"x-vc-bdturing-sdk-version", "3.7.2.cn"},
		{"x-khronos", strconv.FormatUint(uint64(khronos), 10)},
		{"x-ladon", base64.StdEncoding.EncodeToString(be32(khronos))},
		{"x-argus", base64.StdEncoding.EncodeToString(le32(khronos))},
		{"x-gorgon", xGorgon(query, body, khronos, ent.GorgonRandom)},
		{"x-helios", xHelios(khronos, ent.HeliosRandom)},
		{"x-medusa", xMedusa(query, body, khronos, deviceID, versionName, &ent)},
	}
	if body != nil {
		headers = append(headers, [2]string{"Content-Type", "application/json; charset=UTF-8"})
		bodyMD5x := md5.Sum(body)
		headers = append(headers, [2]string{"x-ss-stub", strings.ToUpper(hex.EncodeToString(bodyMD5x[:]))})
	}
	return Signed{Query: query, Headers: headers}
}

func Sign(pairs [][2]string, deviceID, versionName string, body []byte) Signed {
	nowMs := uint64(time.Now().UnixMilli())
	return SignWith(pairs, nowMs, deviceID, versionName, body, Draw(nowMs))
}
