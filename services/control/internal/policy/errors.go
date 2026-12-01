package policy

import "errors"

// ErrNoRoles — пустой набор ролей недопустим (пользователь без роли не имеет прав).
var ErrNoRoles = errors.New("at least one role is required")
