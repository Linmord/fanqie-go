package service

import "testing"

func TestBookReviewSortValue(t *testing.T) {
	cases := map[string]int64{
		"":        1,
		"all":     1,
		"hot":     1,
		"likes":   1, // 暂无抓包证据，回退全部
		"long":    1, // 暂无抓包证据，回退全部
		"unknown": 1,
		"latest":  3,
		"new":     3,
		"time":    3,
		"3":       3,
		"LATEST":  3,
	}
	for in, want := range cases {
		if got := bookReviewSortValue(in); got != want {
			t.Errorf("bookReviewSortValue(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestBookReviewInputValidation(t *testing.T) {
	s := &Service{}
	if _, err := s.BookReviews("  ", "all", "", 20); err == nil {
		t.Fatal("空 bookID 的 BookReviews 应报错")
	}
	if _, err := s.BookReviewSummary(""); err == nil {
		t.Fatal("空 bookID 的 BookReviewSummary 应报错")
	}
}
