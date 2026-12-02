package instanceexec

import "testing"

func TestNumericImageUser(t *testing.T) {
	for _, tc := range []struct {
		value    string
		uid, gid uint32
	}{{"", 0, 0}, {"0", 0, 0}, {"root", 0, 0}, {"1000:1000", 1000, 1000}, {"2000:3000", 2000, 3000}} {
		uid, gid, err := numericImageUser(tc.value)
		if err != nil || uid != tc.uid || gid != tc.gid {
			t.Fatalf("USER %q: %d:%d %v", tc.value, uid, gid, err)
		}
	}
	for _, value := range []string{"1000", "app", "app:app", "-1:0", "1:4294967295", "1:2:3"} {
		if _, _, err := numericImageUser(value); err == nil {
			t.Fatalf("accepted ambiguous USER %q", value)
		}
	}
}
