package main

import "fmt"

func main() {
	base := []int{1, 2, 3, 4}
	window := base[1:3]
	window = append(window, 9)
	window[0] = 7
	fmt.Println(base, window)
}
