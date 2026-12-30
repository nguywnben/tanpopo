import {beforeEach, describe, expect, it} from 'vitest';
import {
  SHELL_SCOPE_STORAGE_KEY,
  parseScopeSearch,
  pickAuthorizedValue,
  readStoredShellScope,
  storeShellScope,
  withScopeParams,
} from './scopeSync';

describe('PG-005 scope URL synchronization', () => {
  beforeEach(() => {
    window.sessionStorage.clear();
  });

  it('parses org/project/env from search params and ignores absent axes', () => {
    expect(parseScopeSearch('?org=org_1&project=prj_1&env=env_1')).toEqual({org: 'org_1', project: 'prj_1', env: 'env_1'});
    expect(parseScopeSearch('?request_id=req_9')).toEqual({});
    expect(parseScopeSearch('')).toEqual({});
  });

  it('rewrites scope params while preserving ou and unrelated params', () => {
    const rewritten = withScopeParams('?ou=ou_7&request_id=req_9&org=old', {org: 'org_2', project: 'prj_2', env: 'env_2'});
    const params = new URLSearchParams(rewritten);
    expect(params.get('org')).toBe('org_2');
    expect(params.get('project')).toBe('prj_2');
    expect(params.get('env')).toBe('env_2');
    expect(params.get('ou')).toBe('ou_7');
    expect(params.get('request_id')).toBe('req_9');
  });

  it('omits empty scope values and is stable when re-applied (no navigate loop)', () => {
    const once = withScopeParams('?org=org_1&project=prj_1&env=env_1', {org: 'org_1', project: '', env: 'env_1'});
    expect(new URLSearchParams(once).has('project')).toBe(false);
    expect(withScopeParams(once, {org: 'org_1', project: '', env: 'env_1'})).toBe(once);
    expect(withScopeParams('', {org: '', project: '', env: ''})).toBe('');
  });

  it('survives F5 via sessionStorage fallback mirror', () => {
    storeShellScope({org: 'org_1', project: 'prj_1', env: ''});
    expect(window.sessionStorage.getItem(SHELL_SCOPE_STORAGE_KEY)).toContain('org_1');
    expect(readStoredShellScope()).toEqual({org: 'org_1', project: 'prj_1'});
  });

  it('validates requested values against authorized scope lists', () => {
    expect(pickAuthorizedValue('prj_2', ['prj_1', 'prj_2'], 'prj_1')).toBe('prj_2');
    expect(pickAuthorizedValue('prj_evil', ['prj_1', 'prj_2'], 'prj_1')).toBe('prj_1');
    expect(pickAuthorizedValue(undefined, ['prj_1'], 'prj_1')).toBe('prj_1');
    expect(pickAuthorizedValue('prj_1', [], '')).toBe('');
  });
});
