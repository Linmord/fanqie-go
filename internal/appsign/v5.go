package appsign

// v5 播放取址签名（v04.10.03 线协议：x-helios / x-medusa / x-khronos）。
// 移植自 baggioyfan/fqapp rust/src/sign/v5.rs（源自 N3urda/hongguoTV），
// 常量换成番茄小说 App（aid=1967 / 7.3.9.32）的画像。
//
// 2026-12 实测：番茄的 player/v1 与 video_tab 取流门接受这套签名（branch 12），
// 旧的 x-argus/x-ladon 签名（appsign.Sign）只能过评论/正文，取流门一律 200 空包。

import (
	"crypto/md5"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	v5AppID       = 1967
	v5VersionCode = "73932"
	v5VersionName = "7.3.9.32"
	v5Channel     = "xiaomi_1967_64"
	v5DeviceType  = "23054RA19C"
	v5OSVersion   = "15"
	v5DeviceBrand = "Redmi"
	v5OSAPI       = "35"
	v5Resolution  = "1080*2460"
	v5DPI         = "523"
	v5License     = int64(1588093228)
	v5UserAgent   = "com.dragon.read/73932 (Linux; U; Android 15; en_US; 23054RA19C; Build/AP3A.240905.015.A2; Cronet/TTNetVersion:8d40f833 2026-03-03 QuicVersion:21ac1950 2025-11-18)"

	v5SboxHex = "53290fe9e51f316f90f74a7e034d367784ab49237cd0135cdc632c322fd3be0e2624a417ecd9151a7ff64f60730a87f9445ec6ada2f865d22b696c4188f24c0df37b75510b939f6bc2fe6883e68bc8c722181ba0bdb08c9871b50c9a16b46eea8eed20ba4b8a14e0fcf1468dbbef05a93e5a9d7dcf06898635c1fd99f5de287a80c594daaab19b6279fbd75070cb52eb2555c456e39e7839853874e2f0013ac0b64742d8ca10e4b79c955de8b843ce4ed464a6a72ed508091c92e7b3eedd1e1dd12afac321618fa3d65f9167c982f43d66a53c6a1997585b346dbf9672ff37cdbc073b2dae11453304df00815476b2a13fccdb30b957a8acafe127400248591238922563e36406d37a24100b7902a028044e218453c2a399199c9d13dc40c55ba67e502273850ebdc1a2e2188b8f2d9e3cb909b8c46a2a9f4a6dd93007eafa65b7b3a881aa908cc74f0ad76bbbb58617c37012ca05a469fd44e62eecf1e4272ce860c0ae5eadf99b20d8f0234174006f3f110d7657d01645d4eff8f71471cbfe1cb2f52648727bf3c9de55153e031b4d61757db63dbf7782eeafe9018a8891362fb14759ac32bab03b349aeb5a377c5156be4c8dfbe13a684bda39cf836697c894545fe0f2491acea9fc6252f4ff1e0fe72bd2df6e67a7f635e5bcc6d1a5dd951d89960887a18eb40c785cdb1f80ed42299333ab98cdd67f316cd54346585dccd759fb722789b08807cc0fda293f7e5e1819bb0353517020b31d3d00374952bea2c421e862040a9ec892a05b266b7a0d0cc316f483b81af39715657ffe32ad8de0c13077646035236ee5363e5f900e9a7cf850a81cd9960b6df73317226f99eaa6fff15cec34acb98246639b918ab2851466a7cdfc4ad1b52c2ae95a58d3734e47ddd5b7560193f644ef9c408b7dee39b4d6aabf4de761e3252d4c7ba3843187745d55e6a5db05d42b45caed43c0c5d0b64bfa9d94a4a9d8f2f0e1a108dcfd288fd2bc1fc7bd675412138169cb09249875ba3b68cfb11180afae104fc9789571c6dfce02413886796ae21e3c488cc21b9f423a066c2eabf98e2fdeeb5776e4f5d09a515ba58cbbab3e37b09fd4f6d9244df80512e84cd7956be301cf64f1429d58577cc241f3a2c655144f81aaf95a4e108da894b38970561ae9002619fbbac91fa922ed202bfc62cb08e0de2a7f3631435f8b47c8a3c563b4db4071ce74c46da6fa696a9e282d1e825d663b93bfd56c48dce1884bb10fccea063929f746443fd830a4232e53da21a1f2d1bdfebc3a02c10a1b8ad31d04fd616590d272ac737e98eb33af60528716bee78ec0ee8699031177277d9cff32542c67caf5f44591681335ae0e178f3409a7803db83892dde5b9b7f0c750e24aef077badd678a09b850b84ec1597e4963cb5e675df1c0d6fb618496ecd76c35c798325590c2fb27a5e"
)

var (
	v5Magic    = hexBytes("2d4b4fca49750d433fb5ae2c226dcc56")
	v5SignKey  = hexBytes("b23c2a470a20d105dc3f8c4438f8272ed46d6c89ffdcdedd5108698d26e9489d")
	v5SboxData = hexBytes(v5SboxHex)
)

var v5HashTable = [64]uint32{
	0xebb64faf, 0x07aadcc2, 0xcf3187bf, 0xe01138ff, 0x6d0bfcff, 0x5a30a3be, 0xb41ad638, 0x34180eb8,
	0xf233eb6f, 0xb1a584cc, 0xccc30dc7, 0x47d1db51, 0xd55653de, 0x70a84fa1, 0x57473c12, 0xf76f0288,
	0x2c077f0a, 0xda0dcad0, 0xfbb86f6c, 0xfdc4cf00, 0x688a020d, 0xe676c6a6, 0x8cd6338b, 0x1a3c8d0e,
	0xcce8b06b, 0x6ad0ed0b, 0xa0522717, 0xdc71ac83, 0x2285db71, 0xd5b4dda6, 0x736f8650, 0x6560306c,
	0x617ce2a6, 0xe423417e, 0x0a40e143, 0x544e4032, 0x88dffb2a, 0x716c1ae0, 0x4c467a88, 0x05b23bb3,
	0xe1d0b866, 0xbaa3dcb8, 0xae3374d3, 0xc3381a50, 0x1702f75b, 0xfe6da368, 0xf0b4cf48, 0x4e0ffbb8,
	0x72aad10d, 0x26c53a3d, 0xf2bce0f6, 0xb4557581, 0x4a257fdd, 0x8c3182a2, 0xab0b3b86, 0x3d5dfb14,
	0x4f103634, 0xd37b52d7, 0x444eff16, 0xeb0a33d1, 0x6ca86f6e, 0x00284ba7, 0x08387cfa, 0x5fb37586,
}

// V5Identity 是参与 v5 签名的设备身份。
type V5Identity struct {
	DeviceID  string
	InstallID string
	Cdid      string
}

// V5Request 是一次签好名的请求。
type V5Request struct {
	URL     string
	Headers [][2]string
}

type v5ProcessState struct {
	nonce     string
	startedMs int64
}

var (
	v5StateOnce sync.Once
	v5State     v5ProcessState
)

func v5ProcessStateFor(nowMs int64) *v5ProcessState {
	v5StateOnce.Do(func() {
		var b [18]byte
		_, _ = crand.Read(b[:])
		v5State = v5ProcessState{
			nonce:     base64.RawURLEncoding.EncodeToString(b[:]),
			startedMs: nowMs,
		}
	})
	return &v5State
}

type v5Entropy struct {
	helios, medusaNonce, packed, message uint32
}

func v5DrawEntropy() v5Entropy {
	var b [16]byte
	_, _ = crand.Read(b[:])
	return v5Entropy{
		helios:      binary.LittleEndian.Uint32(b[0:4]),
		medusaNonce: binary.LittleEndian.Uint32(b[4:8]),
		packed:      binary.LittleEndian.Uint32(b[8:12]),
		message:     binary.LittleEndian.Uint32(b[12:16]),
	}
}

// ---------------------------------------------------------------- proto

type v5Field struct {
	tag  uint32
	kind byte // 's' = sint, 'b' = bytes
	sval int64
	bval []byte
}

func v5Sint(tag uint32, v int64) v5Field   { return v5Field{tag: tag, kind: 's', sval: v} }
func v5Bytes(tag uint32, b []byte) v5Field { return v5Field{tag: tag, kind: 'b', bval: b} }
func v5Str(tag uint32, s string) v5Field   { return v5Field{tag: tag, kind: 'b', bval: []byte(s)} }

func v5Varint(dst []byte, v uint64) []byte {
	for v > 0x7f {
		dst = append(dst, byte(v&0x7f)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func v5Zigzag(v int64) uint64 {
	if v < 0 {
		return uint64(-v)*2 - 1
	}
	return uint64(v) * 2
}

func v5Proto(fields []v5Field) []byte {
	var out []byte
	for _, f := range fields {
		switch f.kind {
		case 's':
			out = v5Varint(out, uint64(f.tag)<<3)
			out = v5Varint(out, v5Zigzag(f.sval))
		case 'b':
			if len(f.bval) == 0 {
				continue
			}
			out = v5Varint(out, uint64(f.tag)<<3|2)
			out = v5Varint(out, uint64(len(f.bval)))
			out = append(out, f.bval...)
		}
	}
	return out
}

// ---------------------------------------------------------------- hash / branch

func v5BranchIV(queryHash, bodyMD5 []byte, ts uint32) uint32 {
	v := getIV(0x20230928, queryHash)
	v = getIV(v, bodyMD5)
	return getIV(v, le32(ts))
}

func v5HashF13(queryHash, bodyMD5 []byte, ts uint32) []byte {
	const seed uint32 = 0x9d4a97c2
	rounds := [11]int{96, 1, 3, 4, 0, 6, 5, 2, 0, 7, 7}
	initialBase := [8]uint32{0x7aba4fc8, 0x67166507, 0x6403fa00, 0x340f512f, 984304912, 3005047866, 2874125293, 2152413264}

	count := seed + ts
	var table [64]uint32
	rot := int((count + 1) & 255)
	for i, v := range v5HashTable {
		table[i] = bits.RotateLeft32(v, -rot)
	}
	shift := (count + 2) & 7
	var pad [4]byte
	for i, v := range [4]uint32{0xfa, 0x45, 0x61, 0xd7} {
		pad[i] = byte((v | (v << 8)) >> shift)
	}
	data := make([]byte, 0, 64)
	data = append(data, queryHash...)
	data = append(data, bodyMD5...)
	data = append(data, le32(ts)...)
	data = append(data, pad[:]...)
	data = append(data, 0, 0, 0, 0, 0, 0, 0x01, 0xa0)

	words := make([]uint32, 0, 128)
	for i := 0; i+4 <= len(data); i += 4 {
		words = append(words, binary.BigEndian.Uint32(data[i:i+4]))
	}
	for i := 0; i < 112; i++ {
		x := words[i+1]
		y := words[i+14]
		w := words[i] + words[i+9] +
			(bits.RotateLeft32(x, 14) ^ bits.RotateLeft32(x, 25) ^ (x >> 3)) +
			(bits.RotateLeft32(y, 13) ^ bits.RotateLeft32(y, 15) ^ (y >> 10))
		words = append(words, w)
	}

	var initial [8]uint32
	for i, v := range initialBase {
		initial[i] = bits.RotateLeft32(v, -int(count))
	}
	state := append([]uint32(nil), initial[:]...)
	for i := 0; i < rounds[0]; i++ {
		base := seed + uint32(i)
		n1 := ((state[rounds[3]] ^ state[rounds[4]]) & state[rounds[1]]) ^ state[rounds[3]]
		x := state[rounds[1]]
		n2 := bits.RotateLeft32(x, 26) ^ bits.RotateLeft32(x, 21) ^ bits.RotateLeft32(x, 7)
		n4 := words[int(base&127)] + n1 + n2 + table[base&63] + state[rounds[5]]
		y := state[rounds[2]]
		n5 := bits.RotateLeft32(y, 30) ^ bits.RotateLeft32(y, 19) ^ bits.RotateLeft32(y, 10)
		n6 := (y & state[rounds[6]]) | ((y | state[rounds[6]]) & state[rounds[7]])
		old := state[rounds[9]]
		last := state[7]
		copy(state[1:], state[:7])
		state[0] = last
		state[rounds[10]] = n5 + n6 + n4
		state[rounds[8]] = old + n4
	}

	expanded := make([]byte, 32)
	for i, v := range state {
		binary.BigEndian.PutUint32(expanded[i*4:], v+initial[i])
	}
	folded := make([]byte, 16)
	for i := 0; i < 16; i++ {
		folded[i] = expanded[i] ^ expanded[i+16]
	}
	out := make([]byte, 20)
	copy(out, folded)
	copy(out[16:], le32(sumMD5(folded)|0x20))
	return out
}

// ---------------------------------------------------------------- AesV5

type v5Aes struct {
	sbox  []byte
	con   [4]int
	order [16]int
	keys  [12][4]byte
}

func v5NewAes(key [16]byte, ts uint32) *v5Aes {
	initialBase := [4]uint32{0xbbb5de72, 0xd4638d5b, 0x92a5f73b, 0x89f8a1c9}
	conAll := [4][4]int{{2, 0, 3, 1}, {1, 3, 2, 0}, {3, 2, 1, 0}, {2, 3, 1, 0}}
	orderAll := [4][16]int{
		{0, 9, 14, 15, 4, 13, 2, 7, 8, 1, 6, 3, 12, 5, 10, 11},
		{0, 9, 14, 11, 4, 13, 2, 3, 8, 1, 6, 15, 12, 5, 10, 7},
		{0, 9, 14, 3, 4, 13, 2, 15, 8, 1, 6, 11, 12, 5, 10, 7},
		{0, 9, 14, 15, 4, 13, 2, 3, 8, 1, 6, 11, 12, 5, 10, 7},
	}
	word := int(ts & 3)
	initial := initialBase[word]
	sbox := v5SboxData[word*256 : (word+1)*256]
	var expanded [48]byte
	ib := le32(initial)
	for off := 0; off < 4; off++ {
		copy(expanded[off*4:], ib)
	}
	for i := 0; i < 16; i++ {
		expanded[i] ^= key[i]
	}
	rotation := uint32(8)
	for index := 4; index < 12; index++ {
		at := 4 * (index - 1)
		a, b, c, d := expanded[at], expanded[at+1], expanded[at+2], expanded[at+3]
		if index&3 == 0 {
			mixed := byte(((initial >> (rotation & 24)) ^ uint32(sbox[b])) & 0xff)
			b = sbox[c]
			c = sbox[d]
			d = sbox[a]
			a = mixed
		}
		rotation += 2
		expanded[at+4] = a ^ expanded[at-12]
		expanded[at+5] = b ^ expanded[at-11]
		expanded[at+6] = c ^ expanded[at-10]
		expanded[at+7] = d ^ expanded[at-9]
	}
	aes := &v5Aes{sbox: sbox, con: conAll[word], order: orderAll[word]}
	for i := 0; i < 12; i++ {
		copy(aes.keys[i][:], expanded[i*4:i*4+4])
	}
	return aes
}

func (a *v5Aes) addCon(rows *[4][4]byte, start int) {
	for r := 0; r < 4; r++ {
		for c := 0; c < 4; c++ {
			rows[r][c] ^= a.keys[start+r][a.con[c]]
		}
	}
}

func (a *v5Aes) block(value [16]byte) [16]byte {
	var rows [4][4]byte
	for r := 0; r < 4; r++ {
		copy(rows[r][:], value[r*4:r*4+4])
	}
	a.addCon(&rows, 0)
	for round := 1; round <= 2; round++ {
		for r := 0; r < 4; r++ {
			for c := 0; c < 4; c++ {
				rows[r][c] = a.sbox[rows[r][c]]
			}
		}
		prev := rows
		for r := 0; r < 4; r++ {
			rows[r] = prev[a.con[r]]
		}
		var flat [16]byte
		for r := 0; r < 4; r++ {
			copy(flat[r*4:], rows[r][:])
		}
		for i := 0; i < 16; i++ {
			rows[i/4][i%4] = flat[a.order[i]]
		}
		if round == 1 {
			for r := 0; r < 4; r++ {
				prevRow := rows[r]
				for c := 0; c < 4; c++ {
					rows[r][c] = prevRow[a.con[c]]
				}
			}
			double := func(v byte) byte {
				out := v << 1
				if v&0x80 != 0 {
					out ^= 0x1b
				}
				return out
			}
			for c := 0; c < 4; c++ {
				sum := rows[0][c] ^ rows[1][c] ^ rows[2][c] ^ rows[3][c]
				first := rows[0][c]
				rows[0][c] ^= sum ^ double(rows[0][c]^rows[1][c])
				rows[1][c] ^= sum ^ double(rows[1][c]^rows[2][c])
				rows[2][c] ^= sum ^ double(rows[2][c]^rows[3][c])
				rows[3][c] ^= sum ^ double(rows[3][c]^first)
			}
		}
		a.addCon(&rows, round*4)
	}
	for r := 0; r < 4; r++ {
		for c := 0; c < 4; c++ {
			rows[r][c] ^= a.keys[4+r][c]
		}
	}
	var out [16]byte
	for r := 0; r < 4; r++ {
		copy(out[r*4:], rows[r][:])
	}
	return out
}

func (a *v5Aes) encrypt(source []byte, iv [16]byte) ([]byte, error) {
	wire := [8]byte{6, 5, 3, 4, 2, 7, 1, 0}
	compact := [8]byte{1, 7, 3, 6, 2, 0, 4, 5}
	if len(source) < 248 {
		return nil, fmt.Errorf("v5 aes payload too short: %d", len(source))
	}
	var plain [32]byte
	for i := 0; i < 31; i++ {
		for pos := 0; pos < 8; pos++ {
			bit := (source[i*8+pos] >> wire[pos]) & 1
			plain[i] |= bit << compact[pos]
		}
	}
	plain[31] = 1
	var head [16]byte
	for i := 0; i < 16; i++ {
		head[i] = plain[i] ^ iv[i]
	}
	first := a.block(head)
	var tail [16]byte
	for i := 0; i < 16; i++ {
		tail[i] = plain[16+i] ^ first[i]
	}
	second := a.block(tail)
	var bitsArr [32]byte
	copy(bitsArr[:16], first[:])
	copy(bitsArr[16:], second[:])
	output := append([]byte(nil), source...)
	for i := 0; i < 31; i++ {
		for pos := 0; pos < 8; pos++ {
			at := i*8 + pos
			bit := (bitsArr[i] >> compact[pos]) & 1
			output[at] = (output[at] & ^(1 << wire[pos])) | (bit << wire[pos])
		}
	}
	result := make([]byte, 0, len(output)+1)
	result = append(result, bitsArr[31])
	result = append(result, output...)
	return result, nil
}

// ---------------------------------------------------------------- ladon (helios)

func v5LadonExpandHashTable(md5Hex string) [288]byte {
	var ht [288]byte
	n := len(md5Hex)
	if n > 32 {
		n = 32
	}
	copy(ht[:], md5Hex[:n])
	load := func(off int) uint64 {
		var v uint64
		for j := 0; j < 8; j++ {
			v |= uint64(ht[off+j]) << uint(j*8)
		}
		return v
	}
	temp := make([]uint64, 4)
	for i := 0; i < 4; i++ {
		temp[i] = load(i * 8)
	}
	b0, b8 := temp[0], temp[1]
	temp = temp[2:]
	for i := 0; i < 34; i++ {
		x9 := b0
		x8 := bits.RotateLeft64(b8, -8)
		x8 += x9
		x8 ^= uint64(i)
		temp = append(temp, x8)
		x8 ^= bits.RotateLeft64(x9, 3)
		for j := 0; j < 8; j++ {
			ht[(i+1)*8+j] = byte((x8 >> uint(j*8)) & 255)
		}
		b0 = x8
		b8 = temp[0]
		temp = temp[1:]
	}
	return ht
}

func v5LadonEncryptBlock(ht *[288]byte, block []byte) [16]byte {
	var data0, data1 uint64
	for i := 0; i < 8; i++ {
		data0 |= uint64(block[i]) << uint(i*8)
		data1 |= uint64(block[8+i]) << uint(i*8)
	}
	for i := 0; i < 34; i++ {
		var h uint64
		for j := 0; j < 8; j++ {
			h |= uint64(ht[i*8+j]) << uint(j*8)
		}
		data1 = h ^ (data0 + bits.RotateLeft64(data1, -8))
		data0 = data1 ^ bits.RotateLeft64(data0, 3)
	}
	var out [16]byte
	for i := 0; i < 8; i++ {
		out[i] = byte(data0 >> uint(i*8))
		out[8+i] = byte(data1 >> uint(i*8))
	}
	return out
}

func v5LadonEncrypt(khronos, lcID, aid int64, randomBytes []byte) string {
	data := fmt.Sprintf("%d-%d-%d", khronos, lcID, aid)
	keygen := append(append([]byte(nil), randomBytes...), []byte(strconv.FormatInt(aid, 10))...)
	sum := md5.Sum(keygen)
	ht := v5LadonExpandHashTable(hex.EncodeToString(sum[:]))
	size := len(data)
	padVal := byte(16 - size%16)
	buf := make([]byte, size+int(padVal))
	copy(buf, data)
	for i := size; i < len(buf); i++ {
		buf[i] = padVal
	}
	var enc []byte
	for i := 0; i < len(buf); i += 16 {
		blk := v5LadonEncryptBlock(&ht, buf[i:i+16])
		enc = append(enc, blk[:]...)
	}
	out := append(append([]byte(nil), randomBytes...), enc...)
	return base64.StdEncoding.EncodeToString(out)
}

func v5Helios(ts, random uint32) string {
	return v5LadonEncrypt(int64(ts), v5License, v5AppID, le32(random))
}

// ---------------------------------------------------------------- medusa

func v5Medusa(queryHash, bodyMD5 []byte, ts uint32, id V5Identity, state *v5ProcessState, ent v5Entropy) string {
	appID := strconv.Itoa(v5AppID)
	license := strconv.FormatInt(v5License, 10)
	f13 := v5HashF13(queryHash, bodyMD5, ts)
	flags := make([]byte, 8)

	device := v5Proto([]v5Field{
		v5Sint(1, 1), v5Sint(2, 2), v5Str(3, appID), v5Str(4, id.DeviceID), v5Str(5, state.nonce), v5Str(6, "!noperm!"),
		v5Str(12, "Asia/Shanghai,8"), v5Str(13, "zh_CN"), v5Str(22, v5OSVersion), v5Sint(25, state.startedMs),
		v5Str(30, v5DeviceType), v5Str(31, "HONOR"), v5Str(32, v5DeviceType), v5Str(34, "HONOR"),
	})
	environment := v5Proto([]v5Field{
		v5Str(6, "v04.10.03.04-bugfix"), v5Str(8, v5Channel), v5Bytes(12, device), v5Str(14, v5VersionName),
	})
	nested := v5Proto([]v5Field{v5Sint(1, 1), v5Sint(2, 1), v5Sint(3, 1), v5Sint(5, 1)})
	message := v5Proto([]v5Field{
		v5Bytes(1, v5Magic), v5Sint(2, 5), v5Sint(3, int64(ent.message)), v5Str(4, appID), v5Str(5, id.DeviceID),
		v5Str(6, license), v5Str(7, v5VersionName), v5Str(8, "v04.10.03-ml-android"), v5Sint(9, 0x040a0300),
		v5Bytes(10, flags), v5Sint(12, int64(ts)), v5Bytes(13, f13), v5Bytes(14, queryHash[:6]), v5Bytes(15, nested),
		v5Sint(17, int64(ts)), v5Str(20, "none"), v5Sint(21, 312), v5Bytes(23, environment),
		v5Str(24, `{"cmr":16777216,"cmr2":16777216,"un_h":11,"vpn":0,"kd":0,"dyn":"","do":1,"tk":true}`),
	})

	seedInput := make([]byte, 0, 68)
	seedInput = append(seedInput, v5SignKey...)
	seedInput = append(seedInput, le32(ent.medusaNonce)...)
	seedInput = append(seedInput, v5SignKey...)
	seedHash := sm3Sum(seedInput)

	high := (ent.medusaNonce >> 16) & 0xff
	seedWord := (high<<11 | (ent.medusaNonce >> 24)) ^ (high >> 5) ^ high
	seed := le32(^seedWord)

	transformed := append([]byte(nil), flags...)
	transformed = append(transformed, xmxor(message, seedHash)...)
	for i, j := 0, len(transformed)-1; i < j; i, j = i+1, j-1 {
		transformed[i], transformed[j] = transformed[j], transformed[i]
	}
	for i := range transformed {
		transformed[i] ^= seed[3-(i&3)]
	}

	check := uint32(0x18000001) | ((uint32(queryHash[0]) & 63) << 14) | ((uint32(f13[0]) & 63) << 8)
	packed := make([]byte, 0, 11+len(transformed))
	packed = append(packed, 0xca)
	packed = append(packed, le32(ent.packed)...)
	packed = append(packed, le32(check)...)
	packed = append(packed, transformed...)
	packed = append(packed, byte(ent.medusaNonce>>16), byte(ent.medusaNonce>>24))

	keySum := md5.Sum(v5SignKey[:16])
	ivSum := md5.Sum(v5SignKey[16:])
	aes := v5NewAes(keySum, ts)
	enc, err := aes.encrypt(packed, ivSum)
	if err != nil {
		return ""
	}

	prefix := append(le32(5), v5Magic...)
	tsBytes := le32(ts)
	for i := range prefix {
		prefix[i] ^= tsBytes[i&3]
	}
	out := append(prefix, byte(ent.medusaNonce), byte(ent.medusaNonce>>8), 0, 1)
	out = append(out, enc...)
	return base64.StdEncoding.EncodeToString(out)
}

// ---------------------------------------------------------------- query / sign

func v5EncodeComponent(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '*' || c == '~' {
			out = append(out, c)
		} else {
			out = append(out, '%', upperHex[c>>4], upperHex[c&0xF])
		}
	}
	return string(out)
}

func v5PlaybackQuery(id V5Identity, ticket int64, extra [][2]string) string {
	pairs := [][2]string{
		{"aid", strconv.Itoa(v5AppID)},
		{"app_name", "novelapp"},
		{"version_code", v5VersionCode},
		{"version_name", v5VersionName},
		{"channel", v5Channel},
		{"device_platform", "android"},
		{"device_type", v5DeviceType},
		{"os_version", v5OSVersion},
		{"update_version_code", v5VersionCode},
		{"iid", id.InstallID},
		{"cdid", id.Cdid},
		{"device_id", id.DeviceID},
		{"ac", "wifi"},
		{"os", "android"},
		{"ssmix", "a"},
		{"device_brand", v5DeviceBrand},
		{"language", "en"},
		{"os_api", v5OSAPI},
		{"manifest_version_code", v5VersionCode},
		{"resolution", v5Resolution},
		{"dpi", v5DPI},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", "phone"},
		{"pv_player", v5VersionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", "0"},
	}
	var b strings.Builder
	writePair := func(k, v string) {
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(v5EncodeComponent(k))
		b.WriteByte('=')
		b.WriteString(v5EncodeComponent(v))
	}
	for _, p := range pairs {
		writePair(p[0], p[1])
	}
	for _, p := range extra {
		writePair(p[0], p[1])
	}
	b.WriteString("&_rticket=")
	b.WriteString(strconv.FormatInt(ticket, 10))
	return b.String()
}

// SignPlaybackV5Get 给 GET 取流门（video_tab）签名，返回完整 URL 与请求头。
func SignPlaybackV5Get(base string, extra [][2]string, id V5Identity) (V5Request, error) {
	if id.DeviceID == "" || id.InstallID == "" || id.Cdid == "" {
		return V5Request{}, fmt.Errorf("v5 设备身份不完整")
	}
	nowMs := time.Now().UnixMilli()
	ts := uint32(nowMs / 1000)
	emptySum := md5.Sum(nil)
	bodyMD5 := emptySum[:]
	state := v5ProcessStateFor(nowMs)
	for off := int64(0); off < 1024; off++ {
		ticket := nowMs + off
		query := v5PlaybackQuery(id, ticket, extra)
		qHash := sm3Sum([]byte(query))
		if v5BranchIV(qHash, bodyMD5, ts)&15 != 12 {
			continue
		}
		ent := v5DrawEntropy()
		medusa := v5Medusa(qHash, bodyMD5, ts, id, state, ent)
		headers := [][2]string{
			{"x-khronos", strconv.FormatUint(uint64(ts), 10)},
			{"x-helios", v5Helios(ts, ent.helios)},
			{"x-medusa", medusa},
			{"User-Agent", v5UserAgent},
			{"Accept", "application/json"},
		}
		return V5Request{URL: base + "?" + query, Headers: headers}, nil
	}
	return V5Request{}, fmt.Errorf("v5 签名未能找到 branch12 ticket")
}
