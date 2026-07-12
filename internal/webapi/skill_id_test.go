package webapi

import (
	"errors"
	"strings"
	"testing"
)

func TestSkillIDRoundTrip(t *testing.T) {
	for _, ref := range []string{
		"folder/search@ecom-x",
		"目录/搜索@电商-x",
		strings.Repeat("a", 120) + "/" + strings.Repeat("b", 120) + "@site",
	} {
		id, err := EncodeSkillID(ref)
		if err != nil {
			t.Fatalf("EncodeSkillID(%q): %v", ref, err)
		}
		got, err := DecodeSkillID(id)
		if err != nil || got != ref {
			t.Fatalf("DecodeSkillID(%q) = %q, %v", id, got, err)
		}
	}
}

func TestSkillIDRejectsMalformedBeforeUse(t *testing.T) {
	id, err := EncodeSkillID("folder/search@ecom-x")
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{
		"", "sid0.bad.bad", id + "0", strings.Replace(id, ".", "%2e", 1),
		"sid1.%252f.0000000000000000", strings.Repeat("a", maxSkillIDBytes+1),
	}
	for _, value := range cases {
		if _, err := DecodeSkillID(value); !errors.Is(err, ErrInvalidSkillID) {
			t.Errorf("DecodeSkillID(%q) err=%v", value, err)
		}
	}
}

func FuzzDecodeSkillIDDoesNotPanic(f *testing.F) {
	f.Add("sid1.Zm9vQGJhcg.0000000000000000")
	f.Fuzz(func(t *testing.T, value string) { _, _ = DecodeSkillID(value) })
}
