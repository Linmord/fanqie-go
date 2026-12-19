package service

import "testing"

func TestRetryCommentFetchRetriesEmptyObject(t *testing.T) {
	calls := 0
	got, err := retryCommentFetch(func() (string, error) {
		calls++
		if calls < 3 {
			return "{}", nil
		}
		return `{"data_list":[],"common_list_info":{"has_more":false,"total":0}}`, nil
	}, "data_list", "comment_list")
	if err != nil {
		t.Fatalf("retryCommentFetch error: %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
	payload, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("payload type = %T, want map[string]any", got)
	}
	if _, ok := payload["data_list"]; !ok {
		t.Fatalf("result missing data_list: %#v", payload)
	}
}

func TestRetryCommentFetchKeepsLegitimateEmptyList(t *testing.T) {
	calls := 0
	_, err := retryCommentFetch(func() (string, error) {
		calls++
		return `{"data_list":[],"common_list_info":{"total":0}}`, nil
	}, "data_list", "comment_list")
	if err != nil {
		t.Fatalf("retryCommentFetch error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("legitimate empty list should not retry, calls = %d", calls)
	}
}
