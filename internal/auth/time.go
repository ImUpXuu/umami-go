package auth

import "time"

func nowUnix() int64 { return time.Now().Unix() }

func nowMillis() int64 { return time.Now().UnixMilli() }
