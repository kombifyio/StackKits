package architecturev2

import (
	"errors"
	"fmt"
	"os"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/runtimeexecutorprocess"
)

type ProductProcessExecutionChannelBinding struct {
	ChannelRef       string
	SiteRef          string
	NodeRef          string
	Executable       string
	ExecutableSHA256 string
}

type productProcessExecutionChannelFactory struct {
	runtimeVersion string
	bindings       map[string]ProductProcessExecutionChannelBinding
}

type productProcessExecutionChannelAdmission struct {
	runtimeVersion string
	binding        ProductProcessExecutionChannelBinding
}

func NewProductProcessExecutionChannelFactory(
	runtimeVersion string,
	bindings []ProductProcessExecutionChannelBinding,
) (ProductExecutionChannelFactory, error) {
	if runtimeVersion == "" || len(bindings) == 0 {
		return nil, errors.New("process execution-channel factory requires a runtime version and bindings")
	}
	closed := make(map[string]ProductProcessExecutionChannelBinding, len(bindings))
	scopes := make(map[[2]string]struct{}, len(bindings))
	for index, binding := range bindings {
		processBinding := runtimeexecutorprocess.Binding{
			ChannelRef: binding.ChannelRef, SiteRef: binding.SiteRef, NodeRef: binding.NodeRef,
			Executable: binding.Executable, ExecutableSHA256: binding.ExecutableSHA256,
		}
		// Home restored on a new server has no Guard yet, and so no operations
		// program. Its own steps do not need one; a step that does is refused
		// when its channel is prepared, before anything runs.
		if err := runtimeexecutorprocess.ValidateBinding(processBinding); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("process execution-channel binding %d: %w", index, err)
		}
		scope := [2]string{binding.SiteRef, binding.NodeRef}
		if _, duplicate := closed[binding.ChannelRef]; duplicate {
			return nil, fmt.Errorf("process execution channel %q is bound more than once", binding.ChannelRef)
		}
		if _, duplicate := scopes[scope]; duplicate {
			return nil, fmt.Errorf("process Site/node %q/%q is bound more than once", binding.SiteRef, binding.NodeRef)
		}
		closed[binding.ChannelRef] = binding
		scopes[scope] = struct{}{}
	}
	return &productProcessExecutionChannelFactory{runtimeVersion: runtimeVersion, bindings: closed}, nil
}

func (f *productProcessExecutionChannelFactory) AdmitExecutionChannel(
	request ProductExecutionChannelRequest,
) (ProductExecutionChannelAdmission, error) {
	if f == nil || f.runtimeVersion == "" || len(f.bindings) == 0 {
		return nil, errors.New("process execution-channel factory is not initialized")
	}
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("process execution-channel request is invalid: %w", err)
	}
	binding, exists := f.bindings[request.ChannelRef]
	if !exists || request.SiteRef != binding.SiteRef || request.NodeRef != binding.NodeRef {
		return nil, fmt.Errorf("execution channel %q is not the configured process Site/node binding", request.ChannelRef)
	}
	return productProcessExecutionChannelAdmission{runtimeVersion: f.runtimeVersion, binding: binding}, nil
}

func (f *productProcessExecutionChannelFactory) executionChannelFor(siteRef, nodeRef string) (string, error) {
	if f == nil || len(f.bindings) == 0 {
		return "", errors.New("process execution-channel factory is not initialized")
	}
	for channelRef, binding := range f.bindings {
		if binding.SiteRef == siteRef && binding.NodeRef == nodeRef {
			return channelRef, nil
		}
	}
	return "", fmt.Errorf("Site/node %q/%q has no configured process execution channel", siteRef, nodeRef)
}

func (a productProcessExecutionChannelAdmission) PrepareExecutionChannel(
	local ProductExecutionChannelLocalExecutor,
) (runtimeexecutor.Executor, error) {
	if local == nil {
		return nil, errors.New("process execution channel requires the exact local router builder")
	}
	localExecutor, err := local()
	if err == nil {
		return localExecutor, nil
	}
	var remoteOnly *ProductRuntimeOwnerLocalAdmissionError
	if !errors.As(err, &remoteOnly) {
		return nil, err
	}
	// A channel containing only explicitly remote owners has no local router.
	// Preserve the admitted process boundary for that closed target set.
	return runtimeexecutorprocess.New(a.runtimeVersion, runtimeexecutorprocess.Binding{
		ChannelRef: a.binding.ChannelRef, SiteRef: a.binding.SiteRef, NodeRef: a.binding.NodeRef,
		Executable: a.binding.Executable, ExecutableSHA256: a.binding.ExecutableSHA256,
	})
}

func (a productProcessExecutionChannelAdmission) PrepareHybridExecutionChannel(
	local func(runtimeexecutor.Executor) (runtimeexecutor.Executor, error),
) (runtimeexecutor.Executor, error) {
	if local == nil {
		return nil, errors.New("hybrid process execution channel requires the exact local router builder")
	}
	remote, err := runtimeexecutorprocess.New(a.runtimeVersion, runtimeexecutorprocess.Binding{
		ChannelRef: a.binding.ChannelRef, SiteRef: a.binding.SiteRef, NodeRef: a.binding.NodeRef,
		Executable: a.binding.Executable, ExecutableSHA256: a.binding.ExecutableSHA256,
	})
	if err != nil {
		return nil, err
	}
	return local(remote)
}

var (
	_ ProductExecutionChannelFactory         = (*productProcessExecutionChannelFactory)(nil)
	_ productExecutionChannelTargetBinder    = (*productProcessExecutionChannelFactory)(nil)
	_ ProductExecutionChannelAdmission       = productProcessExecutionChannelAdmission{}
	_ productHybridExecutionChannelAdmission = productProcessExecutionChannelAdmission{}
)
