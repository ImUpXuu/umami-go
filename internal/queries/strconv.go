package queries

import "strconv"

func strconvFormatInt(n int64) string { return strconv.FormatInt(n, 10) }

// strconvI formats an int.
func strconvI(n int) string { return strconv.Itoa(n) }
