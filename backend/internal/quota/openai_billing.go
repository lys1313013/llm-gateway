package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

const openAIOrganizationURL = "https://api.openai.com/v1/organization/"

var errOpenAISpendLimitNotConfigured = errors.New("OpenAI organization spend limit is not configured")

// UsesOpenAIBilling includes existing official providers without a quota preset.
// An explicit quota URL continues to select the provider's configured integration.
func UsesOpenAIBilling(p models.Provider) bool {
	return !hasQuotaURL(p) && (isOfficialOpenAIURL(p.OpenAIBaseURL) || isOfficialOpenAIURL(p.ResponsesBaseURL))
}

func isOfficialOpenAIURL(base *string) bool {
	if base == nil {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(*base))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "api.openai.com") ||
		(u.Port() != "" && u.Port() != "443") || u.User != nil {
		return false
	}
	switch strings.TrimRight(u.EscapedPath(), "/") {
	case "/v1", "/v1/chat/completions", "/v1/responses":
		return true
	default:
		return false
	}
}

func (f *Fetcher) fetchOpenAIBilling(ctx context.Context, key string) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	client := *f.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	billing := &OpenAIBillingSnapshot{MonthUTC: monthStart.Format("2006-01")}
	var costErr, limitErr error
	billing.Costs, costErr = fetchOpenAICosts(ctx, &client, key, monthStart, now)
	billing.Limit, limitErr = fetchOpenAISpendLimit(ctx, &client, key)
	if costErr != nil && limitErr != nil {
		return Snapshot{}, errors.Join(costErr, limitErr)
	}
	if costErr != nil {
		billing.CostError = costErr.Error()
	}
	if limitErr != nil {
		billing.LimitError = limitErr.Error()
	}
	return Snapshot{DisplayType: DisplayTypeOpenAIBilling, OpenAIBilling: billing, FetchedAt: time.Now()}, nil
}

func fetchOpenAICosts(ctx context.Context, client *http.Client, key string, start, end time.Time) (map[string]float64, error) {
	// At the exact rollover second the query would have an empty time range.
	if end.Unix() <= start.Unix() {
		return map[string]float64{"USD": 0}, nil
	}
	query := url.Values{
		"start_time":   {strconv.FormatInt(start.Unix(), 10)},
		"end_time":     {strconv.FormatInt(end.Unix(), 10)},
		"bucket_width": {"1d"},
		"limit":        {"31"},
	}
	costs := make(map[string]float64)
	seen := make(map[string]bool)
	for {
		var page struct {
			Data []struct {
				Results []struct {
					Amount struct {
						Value    *float64 `json:"value"`
						Currency string   `json:"currency"`
					} `json:"amount"`
				} `json:"results"`
			} `json:"data"`
			HasMore  bool   `json:"has_more"`
			NextPage string `json:"next_page"`
		}
		if err := openAIAdminGet(ctx, client, key, "costs?"+query.Encode(), &page); err != nil {
			return nil, fmt.Errorf("OpenAI 本月费用：%w", err)
		}
		if page.Data == nil {
			return nil, errors.New("OpenAI 本月费用：响应缺少 data")
		}
		for _, bucket := range page.Data {
			for _, result := range bucket.Results {
				currency := strings.ToUpper(result.Amount.Currency)
				if currency == "" || result.Amount.Value == nil {
					return nil, errors.New("OpenAI 本月费用：响应缺少币种或金额")
				}
				costs[currency] += *result.Amount.Value
			}
		}
		if !page.HasMore {
			break
		}
		if page.NextPage == "" || seen[page.NextPage] {
			return nil, errors.New("OpenAI 本月费用：分页游标无效")
		}
		seen[page.NextPage] = true
		query.Set("page", page.NextPage)
	}
	if len(costs) == 0 {
		costs["USD"] = 0
	}
	return costs, nil
}

func fetchOpenAISpendLimit(ctx context.Context, client *http.Client, key string) (*OpenAISpendLimit, error) {
	var response struct {
		Currency       string `json:"currency"`
		ThresholdCents *int64 `json:"threshold_amount"`
		Interval       string `json:"interval"`
		Enforcement    struct {
			Status string `json:"status"`
		} `json:"enforcement"`
	}
	if err := openAIAdminGet(ctx, client, key, "spend_limit", &response); err != nil {
		if errors.Is(err, errOpenAISpendLimitNotConfigured) {
			return nil, nil
		}
		return nil, fmt.Errorf("OpenAI 组织支出上限：%w", err)
	}
	if response.ThresholdCents == nil || *response.ThresholdCents < 0 || response.Currency == "" || response.Interval != "month" {
		return nil, errors.New("OpenAI 组织支出上限：响应缺少有效的月度限额")
	}
	return &OpenAISpendLimit{
		Currency:       strings.ToUpper(response.Currency),
		ThresholdCents: *response.ThresholdCents,
		Enforcement:    response.Enforcement.Status,
	}, nil
}

func openAIAdminGet(ctx context.Context, client *http.Client, key, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openAIOrganizationURL+path, nil)
	if err != nil {
		return errors.New("无法构建请求")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// Avoid exposing the credential or pagination cursor via transport errors.
		return errors.New("请求失败，请检查网络连接或请求超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if path == "spend_limit" && resp.StatusCode == http.StatusNotFound {
			var body struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			data, err := readAllLimited(resp.Body, 8<<10)
			if err == nil && json.Unmarshal(data, &body) == nil && body.Error.Code == "not_found" &&
				body.Error.Message == "No organization spend limit is configured." {
				return errOpenAISpendLimitNotConfigured
			}
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := readAllLimited(resp.Body, maxBodyBytes)
	if err != nil {
		return errors.New("读取响应失败")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("响应格式无效")
	}
	return nil
}
