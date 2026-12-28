// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeStore struct {
	rows      []Row
	byInst    []ListEntry
	upsertErr error
}

func (f *fakeStore) UpsertDescriptor(_ context.Context, row Row) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.rows = append(f.rows, row)
	f.byInst = append(f.byInst, ListEntry{InstallationID: "ins_1", PackageID: "acme.ext-settings", Row: row})
	return nil
}

func (f *fakeStore) ListByVersion(_ context.Context, _ string) ([]Row, error) {
	return f.rows, nil
}

func (f *fakeStore) ListByInstallation(_ context.Context, _ string) ([]ListEntry, error) {
	return f.byInst, nil
}

func (f *fakeStore) ListByOrg(_ context.Context, _ string) ([]ListEntry, error) {
	return f.byInst, nil
}

type fakeProvider struct {
	payload []byte
	err     error
	last    DataRequest
}

func (f *fakeProvider) FetchDataSource(_ context.Context, req DataRequest) ([]byte, error) {
	f.last = req
	return f.payload, f.err
}

type fakeExecutor struct {
	out  []byte
	err  error
	last ActionInvocation
}

func (f *fakeExecutor) ExecuteAction(_ context.Context, inv ActionInvocation) ([]byte, error) {
	f.last = inv
	return f.out, f.err
}

func newTestService(t *testing.T, provider DataProvider, executor ActionExecutor) (*Service, *fakeStore) {
	t.Helper()
	store := &fakeStore{}
	svc, err := NewService(store, provider, executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if _, _, err := svc.ValidateAndPersist(context.Background(), "ev_1", []byte(validDescriptor)); err != nil {
		t.Fatalf("ValidateAndPersist: %v", err)
	}
	return svc, store
}

func TestServiceFetchStripsSecretKeysAndEnforcesCeiling(t *testing.T) {
	provider := &fakeProvider{payload: []byte(`{"settings":{"name":"acme"},"api_token":"should-never-reach-browser"}`)}
	svc, _ := newTestService(t, provider, nil)
	out, source, err := svc.FetchDataSource(context.Background(), "org_1", "ins_1", "overview_data")
	if err != nil {
		t.Fatalf("FetchDataSource: %v", err)
	}
	if source == nil || source.SourceID != "overview_data" {
		t.Fatalf("source = %+v", source)
	}
	if strings.Contains(string(out), "api_token") || strings.Contains(string(out), "should-never-reach-browser") {
		t.Fatalf("secret material leaked into ui-data: %s", out)
	}
	if provider.last.MaxPayloadBytes != 65536 {
		t.Fatalf("provider ceiling = %d", provider.last.MaxPayloadBytes)
	}
	if _, _, err := svc.FetchDataSource(context.Background(), "org_1", "ins_1", "ghost_source"); !errors.Is(err, ErrUnknownDataSource) {
		t.Fatalf("unknown source err = %v", err)
	}
}

func TestServiceFetchFailsClosedWithoutProvider(t *testing.T) {
	svc, _ := newTestService(t, nil, nil)
	if _, _, err := svc.FetchDataSource(context.Background(), "org_1", "ins_1", "overview_data"); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("err = %v, want ErrProviderUnavailable", err)
	}
}

func TestServiceDispatchSecretChannel(t *testing.T) {
	executor := &fakeExecutor{out: []byte(`{"ok":true}`)}
	svc, _ := newTestService(t, nil, executor)
	descriptor, _, _, err := svc.LoadForInstallation(context.Background(), "ins_1")
	if err != nil {
		t.Fatalf("LoadForInstallation: %v", err)
	}

	// Secret in public values is rejected before the executor runs.
	_, _, err = svc.DispatchAction(context.Background(), ActionInvocation{
		InstallationID: "ins_1", ActionID: "save_settings",
		Values: map[string]any{"settings": map[string]any{"api_token": "s3cr3t-value"}},
	}, descriptor)
	if !errors.Is(err, ErrSecretPayloadMisuse) {
		t.Fatalf("leaked secret err = %v", err)
	}

	// Undeclared secret slot is rejected.
	_, _, err = svc.DispatchAction(context.Background(), ActionInvocation{
		InstallationID: "ins_1", ActionID: "save_settings",
		Secrets: map[string]string{"nope_slot": "x"},
	}, descriptor)
	if !errors.Is(err, ErrSecretPayloadMisuse) {
		t.Fatalf("undeclared slot err = %v", err)
	}

	// Proper channel: executor sees the secret, response scrubbed.
	executor.out = []byte(`{"saved":true,"echo":"s3cr3t-value"}`)
	out, action, err := svc.DispatchAction(context.Background(), ActionInvocation{
		OrgID: "org_1", InstallationID: "ins_1", ActionID: "save_settings", ActorID: "prc_1",
		Values:  map[string]any{"settings": map[string]any{"name": "acme"}},
		Secrets: map[string]string{"api_token": "s3cr3t-value"},
	}, descriptor)
	if err != nil {
		t.Fatalf("DispatchAction: %v", err)
	}
	if action == nil || action.ActionID != "save_settings" {
		t.Fatalf("action = %+v", action)
	}
	if executor.last.Secrets["api_token"] != "s3cr3t-value" {
		t.Fatalf("executor did not receive secret via channel: %+v", executor.last.Secrets)
	}
	if strings.Contains(string(out), "s3cr3t-value") {
		t.Fatalf("secret echoed in response: %s", out)
	}
}

func TestServiceDispatchHighRiskFailsClosed(t *testing.T) {
	highRisk := strings.Replace(validDescriptor, `"risk_class": "MUTATING"`, `"risk_class": "HIGH_RISK_FOUR_EYES"`, 1)
	descriptor, _, err := Validate([]byte(highRisk))
	if err != nil {
		t.Fatalf("Validate high-risk descriptor: %v", err)
	}
	executor := &fakeExecutor{out: []byte(`{"ok":true}`)}
	svc, err := NewService(&fakeStore{}, nil, executor)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	_, _, err = svc.DispatchAction(context.Background(), ActionInvocation{ActionID: "save_settings"}, descriptor)
	if !errors.Is(err, ErrFourEyesStagingUnavailable) {
		t.Fatalf("err = %v, want ErrFourEyesStagingUnavailable", err)
	}
	if executor.last.ActionID != "" {
		t.Fatalf("executor ran for high-risk action: %+v", executor.last)
	}
}

func TestSplitActionBody(t *testing.T) {
	values, secrets, err := SplitActionBody([]byte(`{"values":{"a":1},"secret_slots":{"api_token":"v"}}`))
	if err != nil {
		t.Fatalf("SplitActionBody: %v", err)
	}
	if values["a"] == nil || secrets["api_token"] != "v" {
		t.Fatalf("split = %v %v", values, secrets)
	}
	if _, _, err := SplitActionBody([]byte(`{broken`)); err == nil {
		t.Fatal("malformed body accepted")
	}
}
