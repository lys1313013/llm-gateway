package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProviderCredentialsAreWriteOnly(t *testing.T) {
	secret := "synthetic-credential"
	for _, tc := range []struct {
		record any
		flags  map[string]bool
	}{
		{Provider{APIKey: &secret, QuotaAccessToken: &secret, QuotaRefreshToken: &secret, OpenAIAdminAPIKey: &secret},
			map[string]bool{"has_api_key": true, "has_quota_access_token": true, "has_quota_refresh_token": true, "has_openai_admin_api_key": true}},
		{Provider{}, map[string]bool{"has_api_key": false, "has_quota_access_token": false, "has_quota_refresh_token": false, "has_openai_admin_api_key": false}},
		{ModelRoute{APIKey: &secret}, map[string]bool{"has_api_key": true}},
		{ModelRoute{}, map[string]bool{"has_api_key": false}},
	} {
		b, err := json.Marshal(tc.record)
		if err != nil || strings.Contains(string(b), secret) {
			t.Fatalf("%T: unexpected credential in JSON or marshal failure", tc.record)
		}
		var obj map[string]any
		if err := json.Unmarshal(b, &obj); err != nil {
			t.Fatal(err)
		}
		for k, v := range tc.flags {
			if obj[k] != v {
				t.Errorf("%T: expected %s=%t", tc.record, k, v)
			}
		}
		for _, k := range []string{"api_key", "quota_access_token", "quota_refresh_token", "openai_admin_api_key"} {
			if _, ok := obj[k]; ok {
				t.Errorf("%T: unexpected %s", tc.record, k)
			}
		}
	}
}
