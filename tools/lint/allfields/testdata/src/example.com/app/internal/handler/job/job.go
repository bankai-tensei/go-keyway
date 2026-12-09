package job

import "example.com/app/internal/domain"

func params() domain.ListParams {
	return domain.ListParams{Limit: 1} // want `does not set Cursor`
}
