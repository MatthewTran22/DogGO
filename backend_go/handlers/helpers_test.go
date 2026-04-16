package handlers

// ptr returns a pointer to v. Useful for building test structs with optional fields.
func ptr[T any](v T) *T { return &v }
