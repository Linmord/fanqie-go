package appsign

import (
	"bytes"
	"testing"
)

// 测试向量由 fqapp Rust 实现（rust/src/sign/v5.rs，1967 常量版本）在固定输入下生成，
// Go 移植逐字节对齐。
func TestV5MatchesRustVectors(t *testing.T) {
	qh := bytes.Repeat([]byte{0x11}, 32)
	bm := bytes.Repeat([]byte{0x22}, 16)
	ts := uint32(1700000000)
	if got := hexLower(v5HashF13(qh, bm, ts)); got != "30d7521f781c9975ebcaa26cc673b0917458f1fa" {
		t.Fatalf("v5HashF13 = %s", got)
	}
	if got := v5Helios(ts, 0x12345678); got != "eFY0Eq7/BjyR8Rny/3W0CnNPyl9BkaqX5QQHpwFNV+rp+dS9" {
		t.Fatalf("v5Helios = %s", got)
	}
	state := &v5ProcessState{nonce: "AAAAAAAAAAAAAAAAAAAAAAAA", startedMs: 1700000000000}
	ent := v5Entropy{helios: 1, medusaNonce: 0x11223344, packed: 0x55667788, message: 0x99aabbcc}
	id := V5Identity{DeviceID: "dev1", InstallID: "iid1", Cdid: "cdid1"}
	got := v5Medusa(qh, bm, ts, id, state, ent)
	want := "BfFTZS26HK9JhF4mP0T9SSKcnzNEMwABCcqId2ZRAXAEWI8sfjda1dmKxKVSk/AZSCMiz+e13KyiJfMXz40WVyKUKCIEYA8BFU8+peZvb0yyDeGcFIBHQkbrxXSLuSavDOdFd9qUqSd/asxhHJ01meaMBn7Ejm4Du7g2pNtuvrFVFfhZWoVojdWIjERg+xE+fvsNTWDGyYs146tEnFYQU2mNVX2nl24zULKNEMTiIDHG7ecs8yeaa7CqTcOHkiX491WfOr7wVt9nOyPv2lF17YWYr8mCW4DS8YTdvRVz61tDmJZW58Y3mLkomhZVEhB47e0Cv8EWMaoPldxEKK+sZ/mT7Fd35zUF8ySrwhBhcK3y1CYWQ/NRYBVG6fFUCEFelDWUIGRAHEWw6QkNfbBd7aCI+pC0VSEPUR34NIpLFwIYdhl9m5sLfaxt5oHj7QzbPySp2m4aNtW3ujRRBfN3+ZhcA+iKOasJNNwAQLxeXwjxUKKRuMqoIFdloqS5wqomvWvF+6lRjozNMYkdC84AHUHKpEJAB/tlb42+GB4raANp3dpHjHGM3C2LHYXj4GcGW27E4CGH4B0nonWIjA1XPrZG0Gj8Ew8GWGRCExgkpmMzW//+783//u/NIhE="
	if got != want {
		t.Fatalf("v5Medusa mismatch:\n got %s\nwant %s", got, want)
	}
}

func hexLower(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2] = digits[c>>4]
		out[i*2+1] = digits[c&15]
	}
	return string(out)
}
