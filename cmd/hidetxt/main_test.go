package main

import "testing"

func TestHostName(t *testing.T) {
	for d, want := range map[string]bool{
		"notes.example.com": true, "a-b.example.co.uk": true, "xn--d1acufc.example": true,
		"localhost": false, "10.0.0.5": false, "https://notes.example.com/": false, "notes.example.com.": false,
		"-a.example.com": false, "a..example.com": false, "notes.example.com:443": false, "": false, "::1": false,
	} {
		if hostName(d) != want {
			t.Errorf("hostName(%q) = %v, want %v", d, !want, want)
		}
	}
}
