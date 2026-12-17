#!/usr/bin/env python3
# Copyright 2026 The Tanpopo Authors.
# Licensed under the Apache License, Version 2.0.
"""Rendered-manifest assertions for TP-IMP-0057 (FEAT-097).

Runs `helm template` across the split, standalone, OpenShift
arbitrary-UID, air-gap registry, and per-arch image-tag value sets,
then proves the deployment invariants of the unit spec SSOT §6:

- the --admin-listen management plane exists only on its own
  ClusterIP Service + operator-namespace NetworkPolicy, never folded
  into a workload Service;
- least-scope 5-role PG16 secret bindings (dp_app / cp_tenant_app
  only in their owning pods; cp_ops reserved-but-unmounted until the
  3-pool serve wiring lands; migrator and the NOLOGIN definer are
  bound nowhere);
- rootless hardening on every pod (pinned non-root UID unless the
  OpenShift arbitrary-UID profile is selected, read-only rootfs,
  allowPrivilegeEscalation false, capabilities drop ALL);
- the distroless-safe preStop drain hook (`/tanpopo ops
  prestop-sleep`), never a shell;
- split+sqlite fails schema validation before rendering (AC-097-03).

The --self-test mode additionally proves each denying oracle fires:
mutated renders (admin port folded into the data-plane Service,
migrator secret bound to a serving pod) must be rejected.

Exit codes: 0 all assertions pass, 1 an assertion failed,
2 tooling missing (helm or PyYAML).
"""

import argparse
import copy
import subprocess
import sys

try:
    import yaml
except ImportError:  # pragma: no cover - environment guard
    print("ERROR: PyYAML is required (python3 -m pip install PyYAML)", file=sys.stderr)
    sys.exit(2)

ADMIN_PORT = 8081
OPERATOR_NS = "tanpopo-operators"
DP_SECRET = "tanpopo-pg-dp-app"
CP_TENANT_SECRET = "tanpopo-pg-cp-tenant-app"
CP_OPS_SECRET = "tanpopo-pg-cp-ops-app"
MIGRATOR_SECRET = "tanpopo-pg-migrator"


def helm_template(helm, chart, release, extra_args):
    proc = subprocess.run(
        [helm, "template", release, chart, *extra_args],
        capture_output=True, text=True, check=False,
    )
    return proc


def render(helm, chart, release, extra_args):
    proc = helm_template(helm, chart, release, extra_args)
    if proc.returncode != 0:
        raise AssertionError(
            f"helm template failed ({' '.join(extra_args)}):\n{proc.stderr.strip()}"
        )
    return [d for d in yaml.safe_load_all(proc.stdout) if d]


def by_kind(docs, kind):
    return [d for d in docs if d.get("kind") == kind]


def component(doc):
    return (doc.get("metadata", {}).get("labels", {}) or {}).get(
        "app.kubernetes.io/component", ""
    )


def deployment_for(docs, comp):
    for dep in by_kind(docs, "Deployment"):
        tmpl_labels = (
            dep.get("spec", {}).get("template", {}).get("metadata", {}).get("labels", {})
        )
        if tmpl_labels.get("app.kubernetes.io/component") == comp:
            return dep
    return None


def pod_spec(dep):
    return dep["spec"]["template"]["spec"]


def container(dep):
    return pod_spec(dep)["containers"][0]


def env_secret_name(cont, env_name):
    for env in cont.get("env", []) or []:
        if env.get("name") == env_name:
            ref = (env.get("valueFrom", {}) or {}).get("secretKeyRef", {}) or {}
            return ref.get("name")
    return None


def service_ports(svc):
    return [p.get("port") for p in svc.get("spec", {}).get("ports", []) or []]


def check_admin_plane_split(docs, failures, plane_component):
    services = by_kind(docs, "Service")
    admin_svcs = [s for s in services if ADMIN_PORT in service_ports(s)]
    if len(admin_svcs) != 1:
        failures.append(
            f"expected exactly 1 Service exposing admin port {ADMIN_PORT}, found {len(admin_svcs)}"
        )
    else:
        svc = admin_svcs[0]
        if svc.get("spec", {}).get("type") != "ClusterIP":
            failures.append("admin Service must be ClusterIP-only")
        selector = svc.get("spec", {}).get("selector", {}) or {}
        if selector.get("app.kubernetes.io/component") != plane_component:
            failures.append(
                f"admin Service must select component={plane_component}, selector={selector}"
            )
    plane = deployment_for(docs, plane_component)
    if plane is None:
        failures.append(f"missing {plane_component} Deployment")
        return
    args = str(container(plane).get("args", []))
    if f"--admin-listen=0.0.0.0:{ADMIN_PORT}" not in args:
        failures.append(f"{plane_component} must carry --admin-listen=0.0.0.0:{ADMIN_PORT}, args={args}")
    policies = by_kind(docs, "NetworkPolicy")
    admin_policies = []
    for pol in policies:
        for rule in pol.get("spec", {}).get("ingress", []) or []:
            ports = [p.get("port") for p in rule.get("ports", []) or []]
            if ADMIN_PORT in ports:
                admin_policies.append((pol, rule))
    if len(admin_policies) != 1:
        failures.append(
            f"expected exactly 1 NetworkPolicy rule admitting admin port, found {len(admin_policies)}"
        )
    else:
        pol, rule = admin_policies[0]
        sources = str(rule.get("from", []))
        if OPERATOR_NS not in sources or "namespaceSelector" not in sources:
            failures.append(f"admin NetworkPolicy must admit only operator namespace {OPERATOR_NS}, from={sources}")
        sel = pol.get("spec", {}).get("podSelector", {}).get("matchLabels", {}) or {}
        if sel.get("app.kubernetes.io/component") != plane_component:
            failures.append(f"admin NetworkPolicy must select component={plane_component}, selector={sel}")


def check_no_admin_on_workload(docs, failures, workload_components):
    # workload_components are the pure workload planes (data-plane in
    # split mode). The admin-hosting plane legitimately carries
    # --admin-listen, so it is never passed here; its dedicated
    # *-admin Service is likewise exempt by name.
    for svc in by_kind(docs, "Service"):
        if svc["metadata"]["name"].endswith("-admin"):
            continue
        if component(svc) in workload_components and ADMIN_PORT in service_ports(svc):
            failures.append(
                f"workload Service {svc['metadata']['name']} exposes admin port {ADMIN_PORT}"
            )
    for comp in workload_components:
        dep = deployment_for(docs, comp)
        if dep is None:
            continue
        args = str(container(dep).get("args", []))
        if "--admin-listen" in args:
            failures.append(f"workload Deployment {comp} must not carry --admin-listen, args={args}")


def check_hardening(docs, failures, arbitrary_uid=False):
    for dep in by_kind(docs, "Deployment"):
        name = dep["metadata"]["name"]
        psc = pod_spec(dep).get("securityContext", {}) or {}
        if psc.get("runAsNonRoot") is not True:
            failures.append(f"{name}: pod runAsNonRoot must be true")
        if arbitrary_uid:
            for field in ("runAsUser", "runAsGroup", "fsGroup"):
                if field in psc:
                    failures.append(f"{name}: arbitrary-UID profile must omit {field}")
        elif psc.get("runAsUser") != 65532:
            failures.append(f"{name}: pod runAsUser must be pinned UID 65532, got {psc.get('runAsUser')}")
        for cont in pod_spec(dep)["containers"]:
            sc = cont.get("securityContext", {}) or {}
            if sc.get("allowPrivilegeEscalation") is not False:
                failures.append(f"{name}: allowPrivilegeEscalation must be false")
            if sc.get("readOnlyRootFilesystem") is not True:
                failures.append(f"{name}: readOnlyRootFilesystem must be true")
            caps = sc.get("capabilities", {}) or {}
            if "ALL" not in (caps.get("drop") or []):
                failures.append(f"{name}: capabilities.drop must contain ALL")
            if caps.get("add"):
                failures.append(f"{name}: capabilities.add must be empty, got {caps.get('add')}")


def check_secret_bindings_split(docs, failures):
    dp = deployment_for(docs, "data-plane")
    cp = deployment_for(docs, "control-plane")
    if dp is None or cp is None:
        failures.append("split render requires data-plane and control-plane Deployments")
        return
    if env_secret_name(container(dp), "TANPOPO_PG_DSN") != DP_SECRET:
        failures.append("data-plane TANPOPO_PG_DSN must bind the dp_app secret only")
    if env_secret_name(container(cp), "TANPOPO_PG_DSN") != CP_TENANT_SECRET:
        failures.append("control-plane TANPOPO_PG_DSN must bind the cp_tenant_app secret only")
    # cp_ops_app is RESERVED but intentionally unmounted until the
    # owning unit wires the 3-pool OpenPools into serve.go (which
    # today reads only TANPOPO_PG_DSN). Asserting an env binding here
    # would claim a live separation that does not exist, so instead
    # assert the secret is bound NOWHERE (checked alongside migrator
    # in the env scan below).
    if env_secret_name(container(cp), "TANPOPO_PG_CONTROL_OPS_DSN") is not None:
        failures.append("cp_ops DSN must not be env-bound until serve.go consumes the 3-pool wiring")
    for dep in by_kind(docs, "Deployment"):
        for cont in pod_spec(dep)["containers"]:
            for env in cont.get("env", []) or []:
                ref = (env.get("valueFrom", {}) or {}).get("secretKeyRef", {}) or {}
                secret = ref.get("name", "")
                if secret == MIGRATOR_SECRET:
                    failures.append(
                        f"{dep['metadata']['name']}: migrator secret must never bind a serving pod"
                    )
                if secret == CP_OPS_SECRET:
                    failures.append(
                        f"{dep['metadata']['name']}: cp_ops secret must stay unmounted until serve wiring lands"
                    )
                if "definer" in secret:
                    failures.append(
                        f"{dep['metadata']['name']}: NOLOGIN definer role must never receive a DSN secret"
                    )
            # Cross-plane secrets are equally forbidden.
            bound = env_secret_name(cont, "TANPOPO_PG_DSN")
            tmpl_labels = dep["spec"]["template"]["metadata"].get("labels", {}) or {}
            comp = tmpl_labels.get("app.kubernetes.io/component", "")
            if comp == "data-plane" and bound not in (DP_SECRET, None):
                failures.append(f"data-plane binds foreign DSN secret {bound}")
            if comp == "control-plane" and bound not in (CP_TENANT_SECRET, None):
                failures.append(f"control-plane binds foreign DSN secret {bound}")


def check_prestop_hook(docs, failures):
    for dep in by_kind(docs, "Deployment"):
        for cont in pod_spec(dep)["containers"]:
            hook = ((cont.get("lifecycle", {}) or {}).get("preStop", {}) or {}).get("exec", {}) or {}
            command = hook.get("command", []) or []
            if command and command[0] in ("/bin/sh", "sh", "/bin/bash"):
                failures.append(
                    f"{dep['metadata']['name']}: preStop hook must not invoke a shell (distroless)"
                )
    dp = deployment_for(docs, "data-plane") or deployment_for(docs, "standalone")
    if dp is None:
        failures.append("missing data-plane/standalone Deployment for preStop assertion")
        return
    command = (
        (container(dp).get("lifecycle", {}) or {}).get("preStop", {}).get("exec", {}).get("command", [])
    )
    expected = ["/tanpopo", "ops", "prestop-sleep", "--duration=5s"]
    if command != expected:
        failures.append(f"preStop command must be {expected}, got {command}")
    grace = pod_spec(dp).get("terminationGracePeriodSeconds", 0) or 0
    if grace < 300:
        failures.append(f"terminationGracePeriodSeconds must cover hook+drain (>=300), got {grace}")


def run_checks(label, docs, fn, *args, **kwargs):
    failures = []
    fn(docs, failures, *args, **kwargs)
    status = "PASS" if not failures else "FAIL"
    print(f"[{status}] {label}")
    for failure in failures:
        print(f"       - {failure}")
    return failures


def self_test(helm, chart):
    print("== negative fixtures (each oracle must fire) ==")
    docs = render(helm, chart, "tanpopo", [])
    failures = []

    mutated = copy.deepcopy(docs)
    for svc in by_kind(mutated, "Service"):
        if component(svc) == "data-plane":
            svc["spec"]["ports"].append({"name": "admin", "port": ADMIN_PORT, "targetPort": "admin"})
    check_no_admin_on_workload(mutated, failures, {"data-plane"})
    if not failures:
        print("[FAIL] self-test: admin port folded into data-plane Service was NOT detected")
        return 1
    print("[PASS] self-test: admin-port folding detected")

    failures = []
    mutated = copy.deepcopy(docs)
    dp = deployment_for(mutated, "data-plane")
    for env in container(dp).get("env", []):
        if env.get("name") == "TANPOPO_PG_DSN":
            env["valueFrom"]["secretKeyRef"]["name"] = MIGRATOR_SECRET
    check_secret_bindings_split(mutated, failures)
    if not failures:
        print("[FAIL] self-test: migrator secret bound to serving pod was NOT detected")
        return 1
    print("[PASS] self-test: migrator-on-serving-pod detected")

    failures = []
    mutated = copy.deepcopy(docs)
    dp = deployment_for(mutated, "data-plane")
    container(dp)["lifecycle"]["preStop"]["exec"]["command"] = ["/bin/sh", "-c", "sleep 5"]
    check_prestop_hook(mutated, failures)
    if not failures:
        print("[FAIL] self-test: shell preStop hook was NOT detected")
        return 1
    print("[PASS] self-test: shell preStop hook detected")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--chart", default="deploy/helm/tanpopo")
    parser.add_argument("--helm", default="helm")
    parser.add_argument("--self-test", action="store_true", default=True)
    args = parser.parse_args()

    failures = []

    print("== split profile (default values) ==")
    split_docs = render(args.helm, args.chart, "tanpopo", [])
    failures += run_checks("admin plane split", split_docs, check_admin_plane_split, "control-plane")
    failures += run_checks("no admin on workload", split_docs, check_no_admin_on_workload, {"data-plane"})
    failures += run_checks("rootless hardening", split_docs, check_hardening)
    failures += run_checks("5-role secret bindings", split_docs, check_secret_bindings_split)
    failures += run_checks("preStop drain hook", split_docs, check_prestop_hook)

    print("== standalone profile (sqlite) ==")
    sa_docs = render(args.helm, args.chart, "tanpopo", ["--set", "mode=standalone", "--set", "storage.engine=sqlite"])
    failures += run_checks("standalone admin split", sa_docs, check_admin_plane_split, "standalone")
    failures += run_checks("standalone hardening", sa_docs, check_hardening)
    failures += run_checks("standalone preStop", sa_docs, check_prestop_hook)
    sa_dep = deployment_for(sa_docs, "standalone")
    if sa_dep is None or "--role=all" not in str(container(sa_dep).get("args", [])):
        print("[FAIL] standalone must render a single --role=all Deployment")
        failures.append("standalone role=all deployment missing")
    else:
        print("[PASS] standalone single all-role deployment")
    if sa_dep is not None and env_secret_name(container(sa_dep), "TANPOPO_PG_DSN") is not None:
        print("[FAIL] standalone sqlite must not bind any PG DSN secret")
        failures.append("standalone sqlite binds a PG DSN secret")
    else:
        print("[PASS] standalone sqlite binds no PG DSN secret")

    print("== OpenShift arbitrary-UID profile ==")
    uid_docs = render(args.helm, args.chart, "tanpopo", ["--set", "openshift.arbitraryUid=true"])
    failures += run_checks("arbitrary-UID hardening", uid_docs, check_hardening, True)

    print("== air-gap registry profile ==")
    reg_docs = render(args.helm, args.chart, "tanpopo", ["--set", "image.registry=mirror.local:5000"])
    reg_failures = []
    for dep in by_kind(reg_docs, "Deployment"):
        for cont in pod_spec(dep)["containers"]:
            if not str(cont.get("image", "")).startswith("mirror.local:5000/nguywnben/tanpopo:"):
                reg_failures.append(f"{dep['metadata']['name']}: image {cont.get('image')} ignores registry mirror")
    print("[PASS] air-gap registry mirror" if not reg_failures else "[FAIL] air-gap registry mirror")
    for failure in reg_failures:
        print(f"       - {failure}")
    failures += reg_failures

    print("== per-arch image-tag value sets ==")
    for arch in ("linux-amd64", "linux-arm64"):
        docs = render(args.helm, args.chart, "tanpopo", ["--set", f"image.tag=0.41.0-{arch}"])
        arch_failures = []
        check_hardening(docs, arch_failures)
        for dep in by_kind(docs, "Deployment"):
            for cont in pod_spec(dep)["containers"]:
                if not str(cont.get("image", "")).endswith(f":0.41.0-{arch}"):
                    arch_failures.append(f"{dep['metadata']['name']}: image tag must carry {arch} value set")
        print(f"[{'PASS' if not arch_failures else 'FAIL'}] arch value set {arch}")
        for failure in arch_failures:
            print(f"       - {failure}")
        failures += arch_failures

    print("== admin policy survives networkPolicy.enabled=false ==")
    np_off_docs = render(args.helm, args.chart, "tanpopo", ["--set", "networkPolicy.enabled=false"])
    failures += run_checks("admin policy independent of general switch", np_off_docs, check_admin_plane_split, "control-plane")

    print("== AC-097-03 negative: split + sqlite must fail validation ==")
    proc = helm_template(args.helm, args.chart, "tanpopo", ["--set", "mode=split", "--set", "storage.engine=sqlite"])
    if proc.returncode == 0:
        print("[FAIL] split+sqlite rendered instead of failing closed")
        failures.append("split+sqlite must fail schema validation")
    else:
        print("[PASS] split+sqlite rejected before rendering")

    print("== negative: admin port colliding with a workload port must fail ==")
    proc = helm_template(args.helm, args.chart, "tanpopo", ["--set", "adminListener.port=8080"])
    if proc.returncode == 0:
        print("[FAIL] adminListener.port=8080 rendered despite colliding with workload ports")
        failures.append("adminListener.port collision must fail rendering")
    elif "must differ from the workload ports" not in proc.stderr:
        # SA-2b guard: rejection must come from the collision guard,
        # not a Helm type error on the --set string value.
        print(f"[FAIL] --set collision rejected for the wrong reason:\n{proc.stderr.strip()}")
        failures.append("--set collision must fail via the collision guard message")
    else:
        print("[PASS] admin port collision rejected at render time")

    print("== valid --set admin port must render (SA-2b) ==")
    proc = helm_template(args.helm, args.chart, "tanpopo", ["--set", "adminListener.port=8082"])
    if proc.returncode != 0:
        print(f"[FAIL] valid --set adminListener.port=8082 rejected:\n{proc.stderr.strip()}")
        failures.append("valid --set admin port must render")
    elif f"port: 8082" not in proc.stdout:
        print("[FAIL] --set adminListener.port=8082 did not render port 8082")
        failures.append("--set admin port 8082 not rendered")
    else:
        print("[PASS] valid --set admin port renders")

    if args.self_test:
        if self_test(args.helm, args.chart) != 0:
            failures.append("self-test oracle did not fire")

    if failures:
        print(f"render_assertions: {len(failures)} FAILURE(S)")
        return 1
    print("render_assertions: all assertions passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
