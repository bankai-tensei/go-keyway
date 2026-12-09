package domain

type ConflictError struct{ Code, Detail string }

func NewConflict(code, detail string) *ConflictError { return &ConflictError{code, detail} }

func (e *ConflictError) Error() string { return e.Code }
