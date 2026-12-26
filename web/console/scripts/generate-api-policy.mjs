import {readFileSync, writeFileSync} from 'node:fs';
import path from 'node:path';
import {parse} from 'yaml';

const specPath = path.resolve('../../openapi/admin-v1.yaml');
const outputPath = path.resolve('src/api/operation-policy.generated.ts');
const spec = parse(readFileSync(specPath, 'utf8'));
const methods = ['get', 'head', 'options', 'post', 'put', 'patch', 'delete'];
const mutations = new Set(['post', 'put', 'patch', 'delete']);

function resolveParameter(parameter) {
  if (!parameter.$ref) return parameter;
  const name = parameter.$ref.split('/').at(-1);
  return spec.components.parameters[name];
}

// Effective security alternatives for an operation: operation-level security
// wins, then path-item security, then the document root.
function effectiveSecurity(operation, pathItem) {
  return operation.security ?? pathItem.security ?? spec.security ?? [];
}

// An operation is cookie-capable when any security alternative uses a cookie
// scheme (AdminSessionCookie today). Cookie-capable mutations must declare
// X-CSRF-Token (double-submit, mirroring the Go session guard exactly);
// Bearer-only operations (e.g. the eight SCIM 2.0 mutations secured by
// ScimBearerToken) are exempt — they were never cookie-guarded and gain no
// new failure mode (TP-IMP-0048 CSRF precision fix).
function isCookieCapable(security) {
  return security.some(alternative =>
    Object.keys(alternative).some(name => {
      const scheme = spec.components?.securitySchemes?.[name];
      return name.includes('Cookie') || (scheme?.type === 'apiKey' && scheme?.in === 'cookie');
    }),
  );
}

const policies = {};
for (const [route, pathItem] of Object.entries(spec.paths)) {
  for (const method of methods) {
    const operation = pathItem[method];
    if (!operation || typeof operation !== 'object') continue;
    const parameters = [...(pathItem.parameters ?? []), ...(operation.parameters ?? [])].map(resolveParameter);
    const headerNames = new Set(parameters.filter(Boolean).map(parameter => parameter.name));
    const key = `${method.toUpperCase()} ${route}`;
    const csrf = headerNames.has('X-CSRF-Token');
    const ifMatch = headerNames.has('If-Match');
    const security = effectiveSecurity(operation, pathItem);
    const isPublic = Array.isArray(security) && security.length === 0;
    if (mutations.has(method) && !isPublic && isCookieCapable(security) && !csrf) {
      throw new Error(`${key} uses AdminSessionCookie authentication but does not declare X-CSRF-Token.`);
    }
    policies[key] = {csrf, ifMatch};
  }
}

const contents = `// Generated from ../../openapi/admin-v1.yaml; do not edit.\nexport const operationPolicy = ${JSON.stringify(policies, null, 2)} as const;\n`;
writeFileSync(outputPath, contents);
