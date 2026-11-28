package domain

import "errors"

var ErrInvalidRuntimeIntent = errors.New("invalid runtime intent")

// RuntimeIntentAfterAdministrativeAction preserves intent on Enable and
// revokes it on Disable. It never changes runtime observation.
func RuntimeIntentAfterAdministrativeAction(current RuntimeIntent, action LifecycleAction) (RuntimeIntent, error) {
	if !current.Valid() {
		return RuntimeIntentStopped, ErrInvalidRuntimeIntent
	}
	switch action {
	case LifecycleActionEnable:
		return current, nil
	case LifecycleActionDisable:
		return RuntimeIntentStopped, nil
	default:
		return RuntimeIntentStopped, ErrInvalidLifecycleAction
	}
}
