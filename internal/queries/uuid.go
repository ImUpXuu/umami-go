package queries

import "github.com/google/uuid"

func newUUIDImpl() string { return uuid.NewString() }
