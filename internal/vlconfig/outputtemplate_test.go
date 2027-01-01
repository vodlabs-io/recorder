package vlconfig

import "testing"

func TestValidateOutputTemplate(t *testing.T) {
	for _, tmpl := range []string{
		"",
		"   ",
		DefaultOutputTemplate,
		"{platform}/{username}",
		`{platform}\{username}\{datetime}`,
		"recordings/{username}",
		"{year}-{month}/{username}",
	} {
		if err := ValidateOutputTemplate(tmpl); err != nil {
			t.Errorf("ValidateOutputTemplate(%q) = %v, want nil", tmpl, err)
		}
	}

	for _, tmpl := range []string{
		`D:\Media\Loop\Download\{username}`,
		`D:/Media/{platform}/{username}`,
		`d:{username}`,
		`\\nas\share\{username}`,
		`\{platform}\{username}`,
		"/mnt/recordings/{platform}/{username}",
		"/{platform}",
		"  /srv/{username}",
	} {
		if err := ValidateOutputTemplate(tmpl); err == nil {
			t.Errorf("ValidateOutputTemplate(%q) = nil, want an error", tmpl)
		}
	}
}
