package ui

import "testing"

func TestRuneColumns(t *testing.T) {
	line := []rune("日本 go") // columns: 日 0-1, 本 2-3, space 4, g 5, o 6
	for i, want := range []int{0, 2, 4, 5, 6, 7} {
		if got := runeCol(line, i); got != want {
			t.Errorf("runeCol(%d) = %d, want %d", i, got, want)
		}
	}
	for col, want := range []int{0, 1, 1, 2, 2, 3, 4, 5, 5} {
		if got := runeAtCol(line, col); got != want {
			t.Errorf("runeAtCol(%d) = %d, want %d", col, got, want)
		}
	}
}
