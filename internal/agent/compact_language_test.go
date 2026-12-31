package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nook/internal/llm"
)

func TestSummaryLanguageMismatch(t *testing.T) {
	zh := "效能壓測批次 20：追蹤 GraphQL operation `ResolveRecommendations` 的 resolver N+1 查詢與 Redis cache miss 尖峰。"
	for name, tc := range map[string]struct {
		request, summary string
		want             bool
	}{
		"chinese user, english summary":   {zh, "## 1. Task Overview\nThe user runs batch 20 of `ResolveRecommendations` traces.", true},
		"chinese user, chinese summary":   {zh, "## 1. Task Overview\n使用者執行第 20 批 `ResolveRecommendations` 追蹤，檢查 resolver 與 Redis。", false},
		"identifiers do not count":        {zh, "使用者要求追蹤。\n```\nmock-trace-dump --op ResolveRecommendations --batch 20 --node 0 resolver=User.orders.items\n```", false},
		"english user, english summary":   {"Check the rollout status of the worker namespace", "The user asked for the rollout status.", false},
		"english user, chinese summary":   {"Check the rollout status of the worker namespace", "使用者要求檢查 worker 命名空間的滾動更新狀態。", true},
		"japanese user, japanese summary": {"ワーカーのロールアウト状態を確認してください", "ユーザーはロールアウト状態の確認を依頼した。", false},
		"russian user, english summary":   {"Проверьте статус развертывания", "The user asked for the rollout status.", true},
		"no request":                      {"", "anything", false},
	} {
		if got := summaryLanguageMismatch(tc.request, tc.summary); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestCompactionTranslatesMismatchedSummary(t *testing.T) {
	for name, tc := range map[string]struct {
		summary, reply, want string
		requests             int
	}{
		"translated":      {"1. Task Overview\nThe user ran batch 20.", "<summary>1. Task Overview\n使用者執行了第 20 批。</summary>", "使用者執行了第 20 批", 1},
		"bad translation": {"1. Task Overview\nThe user ran batch 20.", "<summary>1. Task Overview\nStill English.</summary>", "The user ran batch 20.", 1},
		"already matches": {"1. Task Overview\n使用者執行了第 20 批。", "", "使用者執行了第 20 批", 0},
	} {
		t.Run(name, func(t *testing.T) {
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				bodies = append(bodies, string(b))
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, forkCompactTextSSE("chat", tc.reply, 50, 20))
			}))
			defer srv.Close()
			cfg := &Config{
				Client:       &llm.Client{BaseURL: srv.URL, APIKey: "test", Model: "mock"},
				ContextLimit: 100000,
				CompactHistory: func(context.Context, []llm.Message) (string, llm.Usage, error) {
					return tc.summary, llm.Usage{}, nil
				},
			}
			history := []llm.Message{
				{Role: "user", Kind: "task", Content: "效能壓測批次 20：追蹤 `ResolveRecommendations` 的 N+1 查詢"},
				{Role: "assistant", Content: "批次 20 結論：完成。"},
			}
			out, usage, err := cfg.Compact(context.Background(), history)
			if err != nil {
				t.Fatal(err)
			}
			if len(bodies) != tc.requests {
				t.Fatalf("requests = %d, want %d", len(bodies), tc.requests)
			}
			if tc.requests > 0 && (!strings.Contains(bodies[0], "Translate the summary below") || strings.Contains(bodies[0], `"tools"`) || usage.CompletionTokens == 0) {
				t.Fatalf("translation request or usage wrong: %v %.200s", usage, bodies[0])
			}
			for _, m := range out {
				if m.Kind == summaryKind {
					if !strings.Contains(m.Content, tc.want) || !strings.Contains(m.Compaction.Summary, tc.want) {
						t.Fatalf("summary body:\n%s", m.Content)
					}
					return
				}
			}
			t.Fatal("no summary message")
		})
	}
}
