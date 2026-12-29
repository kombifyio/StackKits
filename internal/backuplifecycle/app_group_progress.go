package backuplifecycle

import (
	"context"
	"errors"
	"reflect"
)

// AdvanceAppGroup performs at most one dormant Prepare and one Dispatch. Every
// recovery first inspects original handles. No power/404/timeout is admission
// or completion proof. Adoption is signed atomically BEFORE the observed step.
func AdvanceAppGroup(ctx context.Context, g AppGroupControl, action string, persist func(AppGroupControl) error, d AppGroupControlDriver) (AppGroupControl, error) {
	if ctx == nil || persist == nil || d == nil || runtimeControlEffect(&RuntimeControl{}, action) == nil {
		return g, errors.New("app-group control bindings missing")
	}
	if err := admitGroupAdvance(g); err != nil {
		return g, err
	}
	g, err := SettleAppGroup(ctx, g, persist, d)
	if err != nil {
		return g, err
	}
	if done, err := groupActionOutcome(g, action); done || err != nil {
		return g, err
	}
	if !groupActionAllowed(g, action) {
		return g, errors.New("app-group predecessor action changed")
	}
	g, err = dispatchGroupAction(ctx, g, action, persist, d)
	if err != nil {
		return g, err
	}
	g, err = SettleAppGroup(ctx, g, persist, d)
	if err == nil && len(g.Effects) > 0 && g.Effects[len(g.Effects)-1].State == ControlFailed {
		err = ErrAppGroupFailed
	}
	return g, err
}

func admitGroupAdvance(g AppGroupControl) error {
	if err := ValidateAppGroups([]AppGroupControl{g}); err != nil {
		return err
	}
	if g.Closed {
		return errors.New("app-group hold already closed")
	}
	if !g.InitialRunning() {
		return errors.New("initially stopped group requires read-only stopped verification")
	}
	return nil
}

// groupActionOutcome reports whether the last settled effect already is the
// requested action. Only a failed rollback-stop may be attempted again.
func groupActionOutcome(g AppGroupControl, action string) (bool, error) {
	if len(g.Effects) == 0 {
		return false, nil
	}
	last := g.Effects[len(g.Effects)-1]
	if last.Action != action {
		return false, nil
	}
	switch last.State {
	case ControlObserved:
		return true, nil
	case ControlFailed:
		if action != "rollback-stop" {
			return false, ErrAppGroupFailed
		}
		return false, nil
	}
	return false, ErrControlUnresolved
}

// dispatchGroupAction journals every phase before it takes effect.
func dispatchGroupAction(ctx context.Context, g AppGroupControl, action string, persist func(AppGroupControl) error, d AppGroupControlDriver) (AppGroupControl, error) {
	g = CloneAppGroups([]AppGroupControl{g})[0]
	g.Effects = append(g.Effects, AppGroupEffect{Action: action, State: ControlPreparing})
	if err := persist(g); err != nil {
		return g, err
	}
	handle, err := d.Prepare(ctx, action)
	if err != nil || handle == "" {
		return g, errors.Join(ErrControlUnresolved, err)
	}
	i := len(g.Effects) - 1
	g.Effects[i].Handle = handle
	g.Effects[i].State = ControlPrepared
	if err = persist(g); err != nil {
		return g, err
	}
	g.Effects[i].State = ControlDispatched
	if err = persist(g); err != nil {
		return g, err
	}
	if err = d.Dispatch(ctx, handle, action); err != nil {
		return g, errors.Join(ErrControlUnresolved, err)
	}
	return g, nil
}
func SettleAppGroup(ctx context.Context, g AppGroupControl, persist func(AppGroupControl) error, d AppGroupControlDriver) (AppGroupControl, error) {
	if persist == nil || d == nil {
		return g, errors.New("app-group settlement bindings missing")
	}
	if err := ValidateAppGroups([]AppGroupControl{g}); err != nil {
		return g, err
	}
	g = CloneAppGroups([]AppGroupControl{g})[0]
	for i := range g.Effects {
		e := &g.Effects[i]
		if e.State == ControlPreparing || e.State == ControlPrepared || e.State == ControlDispatched {
			if err := witnessGroupEffect(ctx, g, e, persist, d); err != nil {
				return g, err
			}
		}
		if err := adoptGroupEffect(ctx, g, e, persist, d); err != nil {
			return g, err
		}
	}
	return g, nil
}

// groupWitness is what the driver proved about one open effect: a receipt or a
// negative proof, and the generation that goes with it.
type groupWitness struct {
	receipt    *AppGroupReceipt
	negative   *AppGroupNegative
	generation AppGroupGeneration
}

// witnessGroupEffect journals the driver's proof for one open effect. e points
// into g.Effects.
func witnessGroupEffect(ctx context.Context, g AppGroupControl, e *AppGroupEffect, persist func(AppGroupControl) error, d AppGroupControlDriver) error {
	read := readbackGroupEffect
	if e.State == ControlPreparing || e.State == ControlPrepared {
		read = recoverUndispatchedGroupEffect
	}
	witness, err := read(ctx, g, *e, d)
	if err != nil {
		return err
	}
	e.Receipt = witness.receipt
	e.Negative = witness.negative
	e.Generation = &witness.generation
	e.State = ControlAdopted
	if witness.negative != nil {
		e.State = ControlNegativeAdopted
	}
	if err := ValidateAppGroups([]AppGroupControl{g}); err != nil {
		return err
	}
	return persist(g)
}
func recoverUndispatchedGroupEffect(ctx context.Context, g AppGroupControl, e AppGroupEffect, d AppGroupControlDriver) (groupWitness, error) {
	nd, canNegative := d.(AppGroupNegativeDriver)
	if !canNegative {
		return groupWitness{}, ErrControlUnresolved
	}
	n, generation, err := nd.RecoverUndispatched(ctx, g, e)
	if err != nil {
		return groupWitness{}, errors.Join(ErrControlUnresolved, err)
	}
	return groupWitness{negative: &n, generation: generation}, nil
}
func readbackGroupEffect(ctx context.Context, g AppGroupControl, e AppGroupEffect, d AppGroupControlDriver) (groupWitness, error) {
	ok, err := d.Complete(ctx, e.Handle, e.Action)
	if err == nil && ok {
		r, generation, err := d.Readback(ctx, g, e.Handle, e.Action)
		if err != nil {
			return groupWitness{}, err
		}
		return groupWitness{receipt: &r, generation: generation}, nil
	}
	nd, canNegative := d.(AppGroupNegativeDriver)
	if !canNegative {
		return groupWitness{}, errors.Join(ErrControlUnresolved, err)
	}
	n, generation, nerr := nd.ReadbackNegative(ctx, g, e.Handle, e.Action)
	if nerr != nil {
		return groupWitness{}, errors.Join(ErrControlUnresolved, err, nerr)
	}
	return groupWitness{negative: &n, generation: generation}, nil
}

// adoptGroupEffect moves node custody to an adopted generation and then
// journals the settled phase. e points into g.Effects.
func adoptGroupEffect(ctx context.Context, g AppGroupControl, e *AppGroupEffect, persist func(AppGroupControl) error, d AppGroupControlDriver) error {
	settled := ControlObserved
	switch e.State {
	case ControlAdopted:
	case ControlNegativeAdopted:
		settled = ControlFailed
	default:
		return nil
	}
	if err := d.Adopt(ctx, g); err != nil {
		return err
	}
	e.State = settled
	return persist(g)
}

var groupEffectRank = map[string]int{ControlPreparing: 1, ControlPrepared: 2, ControlDispatched: 3, ControlAdopted: 4, ControlObserved: 5, ControlNegativeAdopted: 4, ControlFailed: 5}

// ValidAppGroupTransition enforces append-only intent, immutable G0/binding,
// exact handle retention and one durable phase per owning-journal CAS.
func ValidAppGroupTransition(before, after []AppGroupControl) bool {
	if ValidateAppGroups(after) != nil || len(before) != len(after) {
		return false
	}
	changes := 0
	for i, a := range before {
		changed, valid := groupTransitionChanges(a, after[i])
		if !valid {
			return false
		}
		changes += changed
	}
	return changes == 1
}

// groupTransitionChanges counts the durable steps from a to b, or reports that
// b does not extend a.
func groupTransitionChanges(a, b AppGroupControl) (int, bool) {
	if !sameGroupAnchor(a, b) || a.Closed && !b.Closed {
		return 0, false
	}
	changes := 0
	if a.Closed != b.Closed {
		if !AppGroupRestored(b) || len(a.Effects) != len(b.Effects) {
			return 0, false
		}
		changes++
	}
	if len(b.Effects) != len(a.Effects) && len(b.Effects) != len(a.Effects)+1 {
		return 0, false
	}
	for j, x := range a.Effects {
		y := b.Effects[j]
		if reflect.DeepEqual(x, y) {
			continue
		}
		changes++
		if !validGroupEffectStep(x, y) || !retainsGroupEvidence(x, y) {
			return 0, false
		}
	}
	if len(b.Effects) > len(a.Effects) {
		if b.Effects[len(b.Effects)-1].State != ControlPreparing {
			return 0, false
		}
		changes++
	}
	return changes, true
}

func sameGroupAnchor(a, b AppGroupControl) bool {
	return a.Version == b.Version && reflect.DeepEqual(a.Binding, b.Binding) && reflect.DeepEqual(a.Original, b.Original)
}

// validGroupEffectStep admits the next phase of one effect, or the negative
// settlement of an effect that was never dispatched.
func validGroupEffectStep(x, y AppGroupEffect) bool {
	if x.Action != y.Action || x.Handle != "" && x.Handle != y.Handle {
		return false
	}
	undispatched := (x.State == ControlPreparing || x.State == ControlPrepared) && y.State == ControlNegativeAdopted
	if groupEffectRank[y.State] != groupEffectRank[x.State]+1 && !undispatched {
		return false
	}
	return (x.State != ControlAdopted || y.State == ControlObserved) && (x.State != ControlNegativeAdopted || y.State == ControlFailed)
}

// retainsGroupEvidence allows new receipts, proofs and generations only where
// an effect is adopted.
func retainsGroupEvidence(x, y AppGroupEffect) bool {
	if y.State == ControlNegativeAdopted || x.State == ControlDispatched {
		return true
	}
	return reflect.DeepEqual(x.Receipt, y.Receipt) && reflect.DeepEqual(x.Generation, y.Generation) && reflect.DeepEqual(x.Negative, y.Negative)
}
