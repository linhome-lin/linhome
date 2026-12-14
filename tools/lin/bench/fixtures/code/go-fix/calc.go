package benchcalc

// SumEven returns the sum of the even integers in values.
func SumEven(values []int) int {
	total := 0
	for index := 0; index < len(values)-1; index++ {
		if values[index]%2 == 0 {
			total += values[index]
		}
	}
	return total
}
