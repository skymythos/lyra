package service

import "testing"

func TestSafePortalReturnURL(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested string
		want      string
		wantErr   bool
	}{
		{name: "absolute same origin", requested: "https://console.example.com/billing?done=1", want: "https://console.example.com/billing?done=1"},
		{name: "relative", requested: "/billing", want: "https://console.example.com/billing"},
		{name: "empty uses canonical", requested: "", want: "https://console.example.com/console/billing"},
		{name: "external", requested: "https://evil.example/phish", wantErr: true},
		{name: "scheme relative", requested: "//evil.example/phish", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := safePortalReturnURL("https://console.example.com", tc.requested)
			if (err != nil) != tc.wantErr || (!tc.wantErr && got != tc.want) {
				t.Fatalf("got %q err=%v", got, err)
			}
		})
	}
}
