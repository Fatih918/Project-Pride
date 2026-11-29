package domain

import (
	"errors"
	"strings"
	"time"
)

type LifecycleDesiredState uint8

const (
	LifecycleDesiredStateUnspecified LifecycleDesiredState = iota
	LifecycleDesiredStateDisabled
	LifecycleDesiredStateEnabled
)

type RuntimeObservation uint8

const (
	RuntimeObservationUnknown RuntimeObservation = iota
	RuntimeObservationStopped
	RuntimeObservationStarting
	RuntimeObservationRunning
	RuntimeObservationStopping
	RuntimeObservationFailed
)

// RuntimeIntent is the durable host intent for a Plugin runtime. It is not
// evidence that a worker process exists or is ready.
type RuntimeIntent uint8

const (
	RuntimeIntentStopped RuntimeIntent = iota
	RuntimeIntentStarted
)

func (i RuntimeIntent) Valid() bool {
	return i == RuntimeIntentStopped || i == RuntimeIntentStarted
}

type LifecycleAction uint8

const (
	LifecycleActionUnspecified LifecycleAction = iota
	LifecycleActionEnable
	LifecycleActionDisable
	LifecycleActionStart
	LifecycleActionStop
)

type LifecycleOperationPhase uint8

const (
	LifecycleOperationPhaseUnspecified LifecycleOperationPhase = iota
	LifecycleOperationPhaseRequested
	LifecycleOperationPhaseAuthorized
	LifecycleOperationPhaseApplying
	LifecycleOperationPhaseSucceeded
	LifecycleOperationPhaseFailed
	LifecycleOperationPhaseRecoveryRequired
)

var (
	ErrInvalidLifecycleRecord = errors.New("invalid lifecycle record")
	ErrInvalidLifecycleAction = errors.New("invalid lifecycle action")
)

// LifecycleRecord is the durable administrative view of one Plugin. Runtime
// observation is deliberately separate from desired state.
type LifecycleRecord struct {
	PluginID           PluginID
	SelectedVersion    string
	DesiredState       LifecycleDesiredState
	RuntimeObservation RuntimeObservation
	RuntimeIntent      RuntimeIntent
	Revision           uint64
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (r LifecycleRecord) Validate() error {
	if strings.TrimSpace(string(r.PluginID)) == "" ||
		strings.TrimSpace(r.SelectedVersion) == "" ||
		!r.DesiredState.Valid() ||
		!r.RuntimeObservation.Valid() ||
		!r.RuntimeIntent.Valid() ||
		(r.DesiredState == LifecycleDesiredStateDisabled && r.RuntimeIntent == RuntimeIntentStarted) ||
		r.Revision == 0 ||
		r.CreatedAt.IsZero() ||
		r.UpdatedAt.IsZero() ||
		r.UpdatedAt.Before(r.CreatedAt) {
		return ErrInvalidLifecycleRecord
	}
	return nil
}

func (s LifecycleDesiredState) Valid() bool {
	return s == LifecycleDesiredStateDisabled || s == LifecycleDesiredStateEnabled
}

func (s RuntimeObservation) Valid() bool {
	return s <= RuntimeObservationFailed
}

func (a LifecycleAction) Valid() bool {
	return a == LifecycleActionEnable || a == LifecycleActionDisable ||
		a == LifecycleActionStart || a == LifecycleActionStop
}

func (a LifecycleAction) IsRuntimeAction() bool {
	return a == LifecycleActionStart || a == LifecycleActionStop
}

func (a LifecycleAction) TargetState() (LifecycleDesiredState, error) {
	switch a {
	case LifecycleActionEnable:
		return LifecycleDesiredStateEnabled, nil
	case LifecycleActionDisable:
		return LifecycleDesiredStateDisabled, nil
	default:
		return LifecycleDesiredStateUnspecified, ErrInvalidLifecycleAction
	}
}

// DesiredStateTransition computes the administrative state change only. It
// never changes or infers runtime health.
func DesiredStateTransition(current LifecycleDesiredState, action LifecycleAction) (next LifecycleDesiredState, changed bool, err error) {
	if !current.Valid() {
		return LifecycleDesiredStateUnspecified, false, ErrInvalidLifecycleRecord
	}
	target, err := action.TargetState()
	if err != nil {
		return LifecycleDesiredStateUnspecified, false, err
	}
	return target, current != target, nil
}

// LifecycleOperation stores immutable command identity, safe authorization
// evidence, and bounded outcome metadata. It intentionally contains no
// credentials, raw policy text, or caller-controlled diagnostic strings.
type LifecycleOperation struct {
	OperationID           string
	PrincipalID           string
	PluginID              PluginID
	PluginVersion         string
	Action                LifecycleAction
	Phase                 LifecycleOperationPhase
	FailureCode           string
	DecisionID            string
	PolicyRevision        string
	EvaluatedAt           time.Time
	ReasonCode            string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	RuntimeInstanceID     string
	RuntimeArtifactSHA256 string
}

func (o LifecycleOperation) Validate() error {
	hasAuthorizationEvidence := o.DecisionID != "" ||
		o.PolicyRevision != "" ||
		!o.EvaluatedAt.IsZero() ||
		o.ReasonCode != ""
	if strings.TrimSpace(o.OperationID) == "" ||
		strings.TrimSpace(o.PrincipalID) == "" ||
		strings.TrimSpace(string(o.PluginID)) == "" ||
		strings.TrimSpace(o.PluginVersion) == "" ||
		!o.Action.Valid() ||
		!o.Phase.Valid() ||
		o.CreatedAt.IsZero() ||
		o.UpdatedAt.IsZero() ||
		o.UpdatedAt.Before(o.CreatedAt) ||
		len(o.OperationID) > 128 ||
		len(o.PrincipalID) > 128 ||
		len(string(o.PluginID)) > 256 ||
		len(o.PluginVersion) > 128 ||
		len(o.FailureCode) > 64 ||
		len(o.DecisionID) > 128 ||
		len(o.PolicyRevision) > 128 ||
		len(o.ReasonCode) > 64 ||
		len(o.RuntimeInstanceID) > 128 ||
		len(o.RuntimeArtifactSHA256) > 64 {
		return ErrInvalidLifecycleRecord
	}
	if hasAuthorizationEvidence &&
		(strings.TrimSpace(o.DecisionID) == "" ||
			strings.TrimSpace(o.PolicyRevision) == "" ||
			o.EvaluatedAt.IsZero()) {
		return ErrInvalidLifecycleRecord
	}
	hasRuntimeIdentity := o.RuntimeInstanceID != "" || o.RuntimeArtifactSHA256 != ""
	if hasRuntimeIdentity && (strings.TrimSpace(o.RuntimeInstanceID) == "" ||
		len(o.RuntimeArtifactSHA256) != 64 || o.RuntimeArtifactSHA256 != strings.ToLower(o.RuntimeArtifactSHA256)) {
		return ErrInvalidLifecycleRecord
	}
	if hasRuntimeIdentity {
		for _, char := range o.RuntimeArtifactSHA256 {
			if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
				return ErrInvalidLifecycleRecord
			}
		}
	}
	if o.Action == LifecycleActionStart && !hasRuntimeIdentity {
		return ErrInvalidLifecycleRecord
	}
	if (o.Action == LifecycleActionEnable || o.Action == LifecycleActionDisable) && hasRuntimeIdentity {
		return ErrInvalidLifecycleRecord
	}
	return nil
}

func (p LifecycleOperationPhase) Valid() bool {
	return p >= LifecycleOperationPhaseRequested && p <= LifecycleOperationPhaseRecoveryRequired
}
