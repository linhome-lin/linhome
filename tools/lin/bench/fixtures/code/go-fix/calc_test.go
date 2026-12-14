package benchcalc

import "testing"

func TestSumEven(t *testing.T) {
	cases := []struct {
		name string
		in   []int
		want int
	}{
		{"empty", nil, 0},
		{"all odd", []int{1, 3, 5}, 0},
		{"mixed", []int{1, 2, 3, 4, 6}, 12},
		{"last even", []int{2, 4, 6}, 12},
		{"singleton even", []int{8}, 8},
	}
	for _, tc := range cases {
		if got := SumEven(tc.in); got != tc.want {
			t.Errorf("%s: SumEven(%v) = %d, want %d", tc.name, tc.in, got, tc.want)
		}
	}
}
