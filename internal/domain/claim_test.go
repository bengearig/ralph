package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestMilestoneClaimValidate(t *testing.T) {
	t.Parallel()
	valid := MilestoneClaim{MilestoneID: 1, Holder: "clone", Host: "laptop", Work: "M-1"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate = %v", err)
	}
	for name, change := range map[string]func(*MilestoneClaim){
		"no milestone":    func(c *MilestoneClaim) { c.MilestoneID = 0 },
		"blank holder":    func(c *MilestoneClaim) { c.Holder = " " },
		"blank host":      func(c *MilestoneClaim) { c.Host = "" },
		"blank work":      func(c *MilestoneClaim) { c.Work = "" },
		"long holder":     func(c *MilestoneClaim) { c.Holder = strings.Repeat("h", maxClaimText+1) },
		"host with a tab": func(c *MilestoneClaim) { c.Host = "a\tb" },
		"host with NUL":   func(c *MilestoneClaim) { c.Host = "a\x00b" },
		"not UTF-8":       func(c *MilestoneClaim) { c.Host = "a\xffb" },
	} {
		c := valid
		change(&c)
		if err := c.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
	}
}
