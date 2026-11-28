package domain

import "testing"

func TestRuntimeIntentAfterAdministrativeAction(t *testing.T) {
	tests := []struct {
		name    string
		current RuntimeIntent
		action  LifecycleAction
		want    RuntimeIntent
		wantErr error
	}{
		{"enable preserves stopped", RuntimeIntentStopped, LifecycleActionEnable, RuntimeIntentStopped, nil},
		{"enable preserves started intent", RuntimeIntentStarted, LifecycleActionEnable, RuntimeIntentStarted, nil},
		{"disable revokes started intent", RuntimeIntentStarted, LifecycleActionDisable, RuntimeIntentStopped, nil},
		{"disable remains stopped", RuntimeIntentStopped, LifecycleActionDisable, RuntimeIntentStopped, nil},
		{"invalid intent rejected", RuntimeIntent(99), LifecycleActionEnable, RuntimeIntentStopped, ErrInvalidRuntimeIntent},
		{"invalid action rejected", RuntimeIntentStopped, LifecycleActionUnspecified, RuntimeIntentStopped, ErrInvalidLifecycleAction},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RuntimeIntentAfterAdministrativeAction(tt.current, tt.action)
			if err != tt.wantErr {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("intent = %v, want %v", got, tt.want)
			}
		})
	}
}
