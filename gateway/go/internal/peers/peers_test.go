package peers

import "testing"

func TestCheckID(t *testing.T) {
	for _, id := range []string{"100", "141", "254"} {
		if CheckID(id) != nil {
			t.Errorf("%s should be valid", id)
		}
	}
	for _, id := range []string{"99", "255", "0141", "14", "abc", ""} {
		if CheckID(id) == nil {
			t.Errorf("%q should be invalid", id)
		}
	}
}

func TestCheckKey(t *testing.T) {
	if CheckKey("t/3ssyFRimC06F4nph36VjX8BdTK8Eqynois0MbBQkw=") != nil {
		t.Error("a real public key should be valid")
	}
	for _, k := range []string{"", "abc", "t/3ssyFRimC06F4nph36VjX8BdTK8Eqynois0MbBQ=="} {
		if CheckKey(k) == nil {
			t.Errorf("%q should be invalid", k)
		}
	}
}
