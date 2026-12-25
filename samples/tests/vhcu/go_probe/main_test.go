package main

import "testing"

func TestParseArg(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		index   int
		want    int
		wantErr bool
	}{
		{name: "missing defaults to zero", args: []string{"go_probe", "pinfo"}, index: 2},
		{name: "valid integer", args: []string{"go_probe", "pinfo", "3"}, index: 2, want: 3},
		{name: "invalid integer returns error", args: []string{"go_probe", "pinfo", "card"}, index: 2, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArg(tt.args, tt.index)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseArg() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("parseArg() = %d, want %d", got, tt.want)
			}
		})
	}
}
