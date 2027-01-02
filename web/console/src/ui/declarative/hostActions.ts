// Host action behaviours beyond admin_api_mutation (DOC-13 §6.2):
// copy_to_clipboard writes sanitized plain-text scalars only (never
// secrets, never objects), and navigate_internal accepts strictly
// validated internal Console paths (external origins rejected). Declared
// admin actions dispatch through POST .../ui-actions/{actionId} instead;
// see extensionClient.ts.

const INTERNAL_PATH_RE = /^\/[a-z0-9/_-]+(\?[a-zA-Z0-9=&_-]+)?$/;

export function isInternalConsolePath(path: unknown): path is string {
  return typeof path === 'string' && INTERNAL_PATH_RE.test(path) && !path.startsWith('//');
}

/** Copies a scalar (string/number/boolean) to the clipboard; rejects the rest. */
export async function copySanitizedScalar(
  value: unknown,
  writeText: (text: string) => Promise<void> = text => navigator.clipboard.writeText(text),
): Promise<boolean> {
  if (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean') {
    return false;
  }
  await writeText(String(value));
  return true;
}

/** Navigates only to validated internal paths; returns false otherwise. */
export function navigateInternal(
  path: unknown,
  assign: (path: string) => void = next => window.location.assign(next),
): boolean {
  if (!isInternalConsolePath(path)) return false;
  assign(path);
  return true;
}
