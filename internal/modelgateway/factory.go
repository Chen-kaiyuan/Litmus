package modelgateway

import (
	"errors"
	"fmt"
	"sort"
	"sync/atomic"
)

type factoryEntry struct {
	config  Config
	gateway Gateway
}

type Factory struct {
	current atomic.Pointer[map[int64]factoryEntry]
}

func NewFactory() *Factory {
	factory := &Factory{}
	empty := map[int64]factoryEntry{}
	factory.current.Store(&empty)
	return factory
}

func Prepare(configs map[int64]Config) (map[int64]factoryEntry, error) {
	prepared := make(map[int64]factoryEntry, len(configs))
	ids := make([]int64, 0, len(configs))
	for id := range configs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		config := configs[id]
		gateway, err := newProtocolGateway(config)
		if err != nil {
			return nil, fmt.Errorf("modelgateway: prepare model %d: %w", id, err)
		}
		prepared[id] = factoryEntry{config: config, gateway: gateway}
	}
	return prepared, nil
}

func (f *Factory) Replace(configs map[int64]Config) error {
	prepared, err := Prepare(configs)
	if err != nil {
		return err
	}
	f.Publish(prepared)
	return nil
}

func (f *Factory) Publish(prepared map[int64]factoryEntry) {
	snapshot := make(map[int64]factoryEntry, len(prepared))
	for modelID, entry := range prepared {
		snapshot[modelID] = entry
	}
	f.current.Store(&snapshot)
}

func (f *Factory) Resolve(modelID int64) (Gateway, error) {
	current := f.current.Load()
	if current == nil {
		return nil, errors.New("modelgateway: factory is not initialized")
	}
	entry, ok := (*current)[modelID]
	if !ok {
		return nil, fmt.Errorf("modelgateway: model %d is not registered", modelID)
	}
	return entry.gateway, nil
}

func (f *Factory) ResolvePinned(snapshot RuntimeSnapshot) (ResolvedRuntime, error) {
	current := f.current.Load()
	if current == nil {
		return ResolvedRuntime{}, errors.New("modelgateway: factory is not initialized")
	}
	entry, ok := (*current)[snapshot.ModelID]
	if !ok {
		return ResolvedRuntime{}, fmt.Errorf("modelgateway: pinned model %d is not registered", snapshot.ModelID)
	}
	config := entry.config
	config.APIFormat = snapshot.APIFormat
	config.BaseURL = snapshot.BaseURL
	config.Model = snapshot.Model
	config.Temperature = snapshot.Temperature
	gateway, err := newProtocolGateway(config)
	if err != nil {
		return ResolvedRuntime{}, fmt.Errorf("modelgateway: resolve pinned model %d: %w", snapshot.ModelID, err)
	}
	return ResolvedRuntime{Gateway: gateway, Snapshot: snapshot, CredentialSHA256: entry.config.CredentialSHA256}, nil
}

func newProtocolGateway(config Config) (Gateway, error) {
	switch config.APIFormat {
	case "openai-chat":
		return NewOpenAIChat(config, nil)
	case "openai-responses":
		return NewOpenAIResponses(config, nil)
	case "anthropic-messages":
		return NewAnthropic(config, nil)
	default:
		return nil, fmt.Errorf("modelgateway: unsupported API format %q", config.APIFormat)
	}
}
