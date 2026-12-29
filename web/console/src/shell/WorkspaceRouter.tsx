import {lazy, Suspense} from 'react';
import type {components} from '../api/generated';
import {useI18n} from '../i18n/I18nProvider';
import {Banner} from '../ui/primitives';
import type {ConsoleRoute, Role} from './routes';

type Project = components['schemas']['Project'];
type Environment = components['schemas']['Environment'];
type Session = components['schemas']['AdminSessionResponse'];

const OverviewPage = lazy(() => import('../pages/overview/OverviewPage').then(mod => ({default: mod.OverviewPage})));
const TracesPage = lazy(() => import('../pages/traces/TracesPage').then(mod => ({default: mod.TracesPage})));
const FinOpsPage = lazy(() => import('../pages/finops/FinOpsPage').then(mod => ({default: mod.FinOpsPage})));
const ProvidersPage = lazy(() => import('../pages/providers/ProvidersPage').then(mod => ({default: mod.ProvidersPage})));
const ModelsPage = lazy(() => import('../pages/models/ModelsPage').then(mod => ({default: mod.ModelsPage})));
const RoutingPage = lazy(() => import('../pages/routes/RoutingPage').then(mod => ({default: mod.RoutingPage})));
const ExtensionsPage = lazy(() => import('../pages/extensions/ExtensionsPage').then(mod => ({default: mod.ExtensionsPage})));
const McpHubPage = lazy(() => import('../pages/mcp/McpHubPage').then(mod => ({default: mod.McpHubPage})));
const PlaygroundPage = lazy(() => import('../pages/playground/PlaygroundPage').then(mod => ({default: mod.PlaygroundPage})));
const AccessPage = lazy(() => import('../pages/access/AccessPage').then(mod => ({default: mod.AccessPage})));
const SecurityPage = lazy(() => import('../pages/security/SecurityPage').then(mod => ({default: mod.SecurityPage})));
const OperationsPage = lazy(() => import('../pages/operations/OperationsPage').then(mod => ({default: mod.OperationsPage})));
const OrganizationsAdminPage = lazy(() => import('../pages/orgs/OrganizationsAdminPage').then(mod => ({default: mod.OrganizationsAdminPage})));
const NotificationsPage = lazy(() => import('../pages/notifications/NotificationsPage').then(mod => ({default: mod.NotificationsPage})));

export function WorkspaceRouter({
  route,
  pathname,
  roles,
  activeOrgId,
  multiOrgEnabled,
  onSelectOrg,
  onOrganizationsChanged,
  shredReceipt,
  onShredReceiptChange,
  projects,
  environments,
  projectId,
  environmentId,
  session,
}: {
  route: ConsoleRoute;
  pathname: string;
  roles: Role[];
  activeOrgId: string;
  multiOrgEnabled: boolean;
  onSelectOrg: (orgId: string) => void;
  onOrganizationsChanged: () => void | Promise<void>;
  shredReceipt: components['schemas']['CryptoShredReceipt'] | null;
  onShredReceiptChange: (receipt: components['schemas']['CryptoShredReceipt'] | null) => void;
  projects: Project[];
  environments: Environment[];
  projectId: string;
  environmentId: string;
  session: Session | null;
}) {
  const {t} = useI18n();
  const routeTitle = t(route.labelKey);
  const allowed = route.roles.some(role => roles.includes(role));
  if (!allowed) {
    return (
      <Banner tone="danger" title={t('common.accessRestricted')}>
        {t('shell.roleDenied', {roles: roles.map(r => t(`common.role.${r}`)).join(', ') || t('common.none'), section: routeTitle})}
      </Banner>
    );
  }

  return (
    <Suspense fallback={<p className="tp-muted" role="status">{t('shell.loadingPage', {page: routeTitle})}</p>}>
      {route.path === '/overview' ? <OverviewPage /> : null}
      {route.path === '/observability/traces' ? <TracesPage environmentId={environmentId} roles={roles} /> : null}
      {route.path === '/finops/budgets' ? (
        <FinOpsPage
          pathname={pathname}
          activeOrgId={activeOrgId}
          projects={projects}
          environments={environments}
          projectId={projectId}
          environmentId={environmentId}
          roles={roles}
        />
      ) : null}
      {route.path === '/providers/connections' ? <ProvidersPage pathname={pathname} projectId={projectId} roles={roles} /> : null}
      {route.path === '/models' ? (
        <ModelsPage
          projectId={projectId}
          projects={projects}
          environments={environments}
          environmentId={environmentId}
          roles={roles}
        />
      ) : null}
      {route.path === '/routes' ? <RoutingPage pathname={pathname} projectId={projectId} environmentId={environmentId} roles={roles} /> : null}
      {route.path === '/extensions/installed' ? <ExtensionsPage pathname={pathname} roles={roles} /> : null}
      {route.path === '/mcp/servers' ? <McpHubPage pathname={pathname} projectId={projectId} environmentId={environmentId} roles={roles} /> : null}
      {route.path === '/devtools/playground' ? <PlaygroundPage pathname={pathname} projectId={projectId} environmentId={environmentId} roles={roles} /> : null}
      {route.path === '/access/virtual-keys' ? (
        <AccessPage
          pathname={pathname}
          projectId={projectId}
          projects={projects}
          environmentId={environmentId}
          currentPrincipalId={session?.principal_id ?? ''}
          roles={roles}
        />
      ) : null}
      {route.path === '/security/approvals' ? <SecurityPage pathname={pathname} roles={roles} /> : null}
      {route.path === '/notifications' ? <NotificationsPage projectId={projectId} roles={roles} /> : null}
      {route.path === '/ops/health' && pathname.startsWith('/ops/organizations') ? (
        <OrganizationsAdminPage
          roles={roles}
          activeOrgId={activeOrgId}
          multiOrgEnabled={multiOrgEnabled}
          onSelectOrg={onSelectOrg}
          onOrganizationsChanged={onOrganizationsChanged}
          receipt={shredReceipt}
          onReceiptChange={onShredReceiptChange}
        />
      ) : route.path === '/ops/health' ? (
        <OperationsPage pathname={pathname} projectId={projectId} roles={roles} />
      ) : null}
    </Suspense>
  );
}
