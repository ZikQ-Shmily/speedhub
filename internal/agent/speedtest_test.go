package agent

import "testing"

func TestExtractOoklaStderrError(t *testing.T) {
	eulaAndErr := `==============================================================================

You may only use this Speedtest software and information generated
from it for personal, non-commercial use, through a command line
interface on a personal computer. Your use of this software is subject
to the End User License Agreement, Terms of Use and Privacy Policy at
these URLs:

	https://www.speedtest.net/about/eula
	https://www.speedtest.net/about/terms
	https://www.speedtest.net/about/privacy

==============================================================================

License acceptance recorded. Continuing.

[2026-12-10 08:41:25.102] [error] Configuration - Could not retrieve or read configuration (ConfigurationError)
`
	got := extractOoklaStderrError(eulaAndErr)
	want := "Configuration - Could not retrieve or read configuration (ConfigurationError)"
	if got != want {
		t.Fatalf("extractOoklaStderrError = %q, want %q", got, want)
	}

	eulaOnly := `==============================================================================
You may only use this Speedtest software and information generated from it.
License acceptance recorded. Continuing.
==============================================================================`
	if got := extractOoklaStderrError(eulaOnly); got != "" {
		t.Fatalf("expected empty error when stderr only has EULA banner, got %q", got)
	}
}
