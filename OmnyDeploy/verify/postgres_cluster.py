"""Lifecycle checks confined to the ephemeral cluster created by postgres-cluster.sh."""

import hashlib
import json
import os
import re
import secrets
import subprocess
import sys
import tempfile
import time
from copy import copy
from pathlib import Path

DATABASE_INFO = (
    "SHOW data_directory; SELECT system_identifier FROM pg_control_system(); SHOW server_version;"
)
STOP_REQUIRED = "scale the Deployment to zero"
KEEP_REQUIRED = "managed PVC lacks keep"


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def run(*cmd, data=None, timeout=330):
    return subprocess.run(
        cmd, check=False, input=data, capture_output=True, text=True, timeout=timeout
    )


def output(*cmd, **kwargs):
    result = run(*cmd, **kwargs)
    require(result.returncode == 0, f"{cmd[0]} {cmd[1]} failed: {result.stderr[:400]}")
    return result.stdout.strip()


def uid(obj):
    return obj["metadata"]["uid"]


def mounts(pod, claim):
    return any(
        v.get("persistentVolumeClaim", {}).get("claimName") == claim for v in pod["spec"]["volumes"]
    )


class Trial:
    def __init__(self, ctx, ns, identity, chart, legacy, marker):
        require(
            ctx == "kind-omny-pg-" + marker[:16] and ns.startswith("omny-pg-"), "unexpected context"
        )
        self.ctx = ctx
        self.ns = ns
        self.k = ("kubectl", "--context", ctx, "-n", ns)
        self.h = ("helm", "--kube-context", ctx, "-n", ns)
        require(uid(self.get("namespace", ns)) == identity, "wrong namespace")
        self.chart = chart
        self.legacy = legacy
        self.marker = marker
        self.base = (
            "--set",
            "postgres.password=test,server.jwtSecret=test,nats.enabled=false,server.enabled=false,frontend.enabled=false,logs.enabled=false",
        )
        self.rel = "probe"
        self.claim = self.name

    @property
    def name(self):
        return self.rel + "-postgres"

    def get(self, *args):
        return json.loads(output(*self.k, "get", *args, "-o", "json", timeout=30))

    def pod(self):
        pods = [p for p in self.get("pods")["items"] if mounts(p, self.claim)]
        require(len(pods) == 1, "expected one consumer")
        pod = pods[0]
        require(
            not pod["metadata"].get("deletionTimestamp")
            and [(c["name"], c["ready"]) for c in pod["status"]["containerStatuses"]]
            == [("postgres", True)],
            "not ready",
        )
        return pod

    def sql(self, statement):
        return output(
            *self.k,
            "exec",
            "-i",
            "deployment/" + self.name,
            "-c",
            "postgres",
            "--",
            "sh",
            "-ec",
            'export PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=4; exec psql -X -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atq -v ON_ERROR_STOP=1',
            data=statement,
            timeout=15,
        )

    def initialize(self):
        self.info = self.sql(DATABASE_INFO)
        self.sql(f"""
            BEGIN;
            CREATE TABLE public.is25_marker(id integer PRIMARY KEY, token text NOT NULL);
            INSERT INTO public.is25_marker VALUES (1,'{self.marker}');
            COMMIT;
        """)
        self.verify()

    def verify(self):
        require(
            self.sql("SELECT token FROM public.is25_marker ORDER BY id;") == self.marker,
            "marker mismatch",
        )
        require(
            self.sql(DATABASE_INFO) == self.info,
            "database identity changed",
        )
        print(self.rel, self.claim, "pod", uid(self.pod()), "SQL OK")

    def ready(self):
        output(*self.k, "rollout", "status", "deployment/" + self.name, "--timeout=180s")
        self.pod()
        deadline = time.monotonic() + 60
        while True:
            try:
                if self.sql("SELECT 1;") == "1":
                    return
            except RuntimeError:
                pass
            require(time.monotonic() < deadline, "SQL readiness timeout")
            time.sleep(1)

    def binding(self, claim):
        pvc = self.get("pvc", claim)
        require(
            pvc["status"]["phase"] == "Bound" and not pvc["metadata"].get("deletionTimestamp"),
            "lost PVC",
        )
        pv = self.get("pv", pvc["spec"]["volumeName"])
        require(
            pv["spec"]["claimRef"]["uid"] == uid(pvc)
            and pv["spec"]["persistentVolumeReclaimPolicy"]
            and not pv["metadata"].get("deletionTimestamp"),
            "lost PV",
        )
        return (
            uid(pvc),
            pv["metadata"]["name"],
            uid(pv),
            pv["spec"]["persistentVolumeReclaimPolicy"],
        )

    def manifest(self, mode):
        raw = output(*self.h, "get", "manifest", self.rel)
        claims = output(
            "yq",
            "eval",
            "-N",
            "-o=json",
            "-I=0",
            'select(.kind=="PersistentVolumeClaim") | .metadata.name',
            "-",
            data=raw,
        )
        require(
            claims == ("" if mode == "external" else json.dumps(self.name)),
            "wrong managed PVC count",
        )
        if mode != "external":
            policy = output(
                "yq",
                "eval",
                "-N",
                'select(.kind=="PersistentVolumeClaim") | .metadata.annotations."helm.sh/resource-policy"',
                "-",
                data=raw,
            )
            live = self.get("pvc", self.name)["metadata"]["annotations"].get(
                "helm.sh/resource-policy"
            )
            require(
                (policy, live) == (("null", None) if mode == "legacy" else ("keep", "keep")),
                "saved or live policy mismatch",
            )
        dep = self.get("deployment", self.name)
        strategy = dep["spec"]["strategy"]
        require(
            dep["spec"]["replicas"] == 1
            and (
                strategy["type"] == "RollingUpdate" and strategy.get("rollingUpdate")
                if mode == "legacy"
                else strategy == {"type": "Recreate"}
            ),
            "strategy mismatch",
        )
        require(self.revision()["status"] == "deployed", "release not deployed")
        return uid(dep)

    def revision(self):
        return json.loads(output(*self.h, "history", self.rel, "-o", "json"))[-1]

    def deploy(self, action, claim="", *extra, legacy=False):
        started = time.monotonic()
        args = ("--set-string", "postgres.existingClaim=" + claim) if claim or not legacy else ()
        output(
            *self.h,
            action,
            self.rel,
            self.legacy if legacy else self.chart,
            *self.base,
            *args,
            *extra,
            "--wait",
            "--timeout",
            "5m",
        )
        self.claim = self.name if legacy or not claim else claim
        self.ready()
        print(action, self.rel, self.claim, "to SQL", round(time.monotonic() - started, 2))
        return self.manifest("legacy" if legacy else "external" if claim else "managed")

    def preview_upgrade(self):
        def identity():
            return self.revision(), self.binding(self.claim), uid(self.pod())

        before = identity()
        for mode in ("--dry-run", "--dry-run=client", "--dry-run=server"):
            result = run(*self.h, "upgrade", self.rel, self.chart, mode, "--hide-secret")
            require(before == identity(), f"{mode} changed release, volume or Pod")
            self.verify()
            require(result.returncode == 0, f"{self.claim} {mode}: exit {result.returncode}")
            print("preview", self.claim, mode, "OK")

    def reject_activation(self, revision, reason, *args, binding=None):
        for flags in (("--dry-run=server", "--hide-secret"), ()):
            result = run(*self.h, "upgrade", self.rel, self.chart, *self.base, *args, *flags)
            require(
                result.returncode and reason in result.stderr,
                f"expected {reason}: {result.stderr[:350]}",
            )
            require(
                not self.deployment_exists()
                and revision == self.revision()
                and (binding is None or binding == self.binding(self.claim)),
                "rejected activation changed resources",
            )
            print("activation", flags[0] if flags else "upgrade", "refused", reason)

    def reject(self, reason, *args, live=True):
        def identity():
            dep = self.get("deployment", self.name)
            return self.revision(), self.binding(self.claim), uid(dep), dep["spec"]

        before = identity()
        old = uid(self.pod()) if live else None
        result = run(*self.h, "upgrade", self.rel, self.chart, *self.base, *args)
        require(
            result.returncode != 0 and reason in result.stderr,
            f"expected {reason}: {result.stderr[:350]}",
        )
        require(
            before == identity(),
            "rejection changed release or claim",
        )
        if live:
            require(uid(self.pod()) == old, "pod replaced on refusal")
            self.verify()
        print("refused", reason)

    def uninstall(self):
        before = self.binding(self.claim)
        output(
            *self.h, "uninstall", self.rel, "--cascade", "foreground", "--wait", "--timeout", "5m"
        )
        require(
            not self.get("pods", "-l", "app=" + self.name)["items"]
            and not output(
                *self.k, "get", "deployment", self.name, "--ignore-not-found", "-o", "name"
            ),
            "workload survived",
        )
        require(before == self.binding(self.claim), "uninstall lost volume")
        print("uninstall retained", before)

    def restart(self, claim):
        snapshot = self.get("pods")
        (old,) = [p for p in snapshot["items"] if mounts(p, self.claim)]
        version = snapshot["metadata"]["resourceVersion"]
        before = self.binding(self.claim)
        url = f"/api/v1/namespaces/{self.ns}/pods?watch=true&resourceVersion={version}&timeoutSeconds=300"
        started = time.monotonic()
        # A single raw stream, no reconnects. Never store Pod specs or credentials.
        with tempfile.TemporaryDirectory() as directory:
            hook = Path(directory) / "rollout"
            hook.write_text("""#!/bin/sh
exec yq eval '(select(.kind=="Deployment") | .spec.template.metadata.annotations."test.omny/rollout") = "restart"' -
""")
            hook.chmod(0o700)
            with subprocess.Popen([*self.k, "get", "--raw", url], stdout=subprocess.PIPE) as watch:
                try:
                    self.deploy("upgrade", claim, "--post-renderer", str(hook))
                    new = self.pod()
                    require(uid(old) != uid(new), "no rollout")
                    self.verify()
                    require(before == self.binding(self.claim), "binding changed on restart")
                    finished = None
                    first_running = None
                    unavailable = None
                    for line in watch.stdout:
                        event = json.loads(line)
                        require(event["type"] in ("ADDED", "MODIFIED", "DELETED"), "watch failed")
                        pod = event["object"]
                        if not mounts(pod, self.claim):
                            continue
                        require(uid(pod) in (uid(old), uid(new)), "extra consumer")
                        statuses = pod.get("status", {}).get("containerStatuses", [])
                        state = next((c["state"] for c in statuses if c["name"] == "postgres"), {})
                        print(
                            event["type"],
                            uid(pod),
                            list(state),
                            pod["metadata"].get("deletionTimestamp"),
                        )
                        if uid(pod) == uid(old):
                            if not statuses or not statuses[0].get("ready"):
                                unavailable = unavailable or next(
                                    (
                                        c["lastTransitionTime"]
                                        for c in pod["status"].get("conditions", [])
                                        if c["type"] == "Ready" and c["status"] == "False"
                                    ),
                                    None,
                                )
                            if "terminated" in state:
                                finished = state["terminated"]["finishedAt"]
                            elif "running" in state:
                                require(not finished, "old container resumed")
                        elif "running" in state:
                            start = state["running"]["startedAt"]
                            require(
                                finished and finished <= start and not statuses[0]["restartCount"],
                                "missing stop evidence or overlap",
                            )
                            first_running = first_running or start
                            require(start == first_running, "unexpected container restart")
                            if not statuses[0]["ready"]:
                                continue
                            ready = next(
                                c["lastTransitionTime"]
                                for c in pod["status"]["conditions"]
                                if c["type"] == "Ready" and c["status"] == "True"
                            )
                            print("old not ready", unavailable, "new ready", ready)
                            require(watch.poll() is None, "watch disconnected")
                            print(
                                "stop",
                                finished,
                                "start",
                                start,
                                "upgrade through SQL",
                                round(time.monotonic() - started, 2),
                            )
                            return
                        elif uid(pod) == uid(new):
                            require("terminated" not in state, "new container failed")
                    raise RuntimeError("watch ended before restart evidence")
                finally:
                    watch.terminate()
                    try:
                        watch.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        watch.kill()

    def create_claim(self, name):
        output(
            *self.k,
            "create",
            "-f",
            "-",
            data=json.dumps(
                {
                    "apiVersion": "v1",
                    "kind": "PersistentVolumeClaim",
                    "metadata": {"name": name},
                    "spec": {
                        "accessModes": ["ReadWriteOnce"],
                        "resources": {"requests": {"storage": "10Gi"}},
                    },
                }
            ),
        )

    def mount(self, claim, readonly):
        name = "storage-" + claim
        spec = {
            "restartPolicy": "Never",
            "terminationGracePeriodSeconds": 2,
            "containers": [
                {
                    "name": "copy",
                    "image": "timescale/timescaledb:2.16.1-pg16",
                    "command": ["sleep", "600"],
                    "volumeMounts": [{"name": "disk", "mountPath": "/disk", "readOnly": readonly}],
                }
            ],
            "volumes": [{"name": "disk", "persistentVolumeClaim": {"claimName": claim}}],
        }
        output(
            *self.k,
            "create",
            "-f",
            "-",
            data=json.dumps(
                {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name}, "spec": spec}
            ),
        )
        output(*self.k, "wait", "--for=condition=Ready", "pod/" + name, "--timeout=90s")
        return name

    def stop(self):
        pod = self.pod()["metadata"]["name"]
        output(*self.k, "scale", "deployment/" + self.name, "--replicas=0")
        deadline = time.monotonic() + 12
        while True:
            db = self.get("deployment", self.name)
            terminating = self.get("pod", pod)["metadata"].get("deletionTimestamp")
            if (
                terminating
                and db["spec"]["replicas"] == 0
                and not db["status"].get("replicas")
                and db["status"]["observedGeneration"] == db["metadata"]["generation"]
            ):
                break
            require(time.monotonic() < deadline, "no terminating window")
            time.sleep(0.2)
        self.reject(
            "still referenced by a Pod",
            "--set-string",
            "postgres.existingClaim=external",
            live=False,
        )
        require(self.get("pod", pod)["metadata"].get("deletionTimestamp"), "missed terminating Pod")
        output(*self.k, "wait", "--for=delete", "pod/" + pod, "--timeout=90s")
        output(*self.k, "rollout", "status", "deployment/" + self.name, "--timeout=90s")
        require(
            not any(mounts(p, self.claim) for p in self.get("pods")["items"]), "source still in use"
        )

    def copy(self, target):
        source = self.mount(self.claim, True)
        with tempfile.TemporaryFile() as archive:
            subprocess.run(
                [
                    *self.k,
                    "exec",
                    source,
                    "--",
                    "sh",
                    "-ec",
                    "cd /disk; test ! -f postmaster.pid; test -s PG_VERSION; tar cf - .",
                ],
                stdout=archive,
                check=True,
                timeout=90,
            )
            output(*self.k, "delete", "pod", source, "--timeout=90s")
            archive.seek(0)
            digest = hashlib.sha256()
            for chunk in iter(lambda: archive.read(1024 * 1024), b""):
                digest.update(chunk)
            print("cold archive bytes", archive.tell(), "sha256", digest.hexdigest())
            archive.seek(0)
            dest = self.mount(target, False)
            subprocess.run(
                [
                    *self.k,
                    "exec",
                    "-i",
                    dest,
                    "--",
                    "sh",
                    "-ec",
                    'cd /disk; test -z "$(ls -A)"; tar xpf -; test -s PG_VERSION',
                ],
                stdin=archive,
                check=True,
                timeout=90,
            )
        return dest

    def disable(self):
        pod = self.pod()["metadata"]["name"]
        output(*self.k, "scale", "deployment/" + self.name, "--replicas=0")
        output(*self.k, "wait", "--for=delete", "pod/" + pod, "--timeout=90s")
        output(*self.k, "rollout", "status", "deployment/" + self.name, "--timeout=90s")
        output(
            *self.h,
            "upgrade",
            self.rel,
            self.chart,
            *self.base,
            "--set",
            "postgres.enabled=false",
            "--wait",
        )
        require(
            self.revision()["status"] == "deployed" and not self.deployment_exists(),
            "disable failed",
        )

    def deployment_exists(self):
        return bool(
            output(*self.k, "get", "deployment", self.name, "--ignore-not-found", "-o", "name")
        )

    def reconnect(self, external):
        binding = self.binding(self.claim)
        self.disable()
        revision = self.revision()
        claim = self.claim if external else ""

        def blocked(reason, target, confirmation=""):
            self.reject_activation(
                revision,
                reason,
                "--set-string",
                f"postgres.existingClaim={target},postgres.confirmClaimUID={confirmation}",
                binding=binding,
            )

        sleeper = self.mount(self.claim, True)
        blocked("still referenced by a Pod", claim, binding[0])
        output(*self.k, "delete", "pod", sleeper, "--timeout=90s")
        blocked("target PVC missing", "absent", binding[0])
        blocked("verify the restored data", claim, "wrong")
        blocked("verify the restored data", claim)
        self.deploy("upgrade", claim, "--set-string", "postgres.confirmClaimUID=" + binding[0])
        require(binding == self.binding(self.claim), "new binding after enable")
        self.verify()
        print("reactivated", self.claim, binding)

    def first_enable(self):
        self.rel = "fresh"
        output(
            *self.h,
            "install",
            self.rel,
            self.chart,
            *self.base,
            "--set",
            "postgres.enabled=false",
            "--wait",
        )
        self.reject_activation(self.revision(), "no managed PVC")
        self.deploy("upgrade", "", "--set", "postgres.createNewClaim=true")
        self.initialize()
        self.uninstall()

    def managed(self):
        dep = self.deploy("install", legacy=True)
        self.initialize()
        original = self.binding(self.name)
        print("legacy", dep, original, self.info)
        for opt in ("postgres.existingClaim=" + self.name, "postgres.enabled=false"):
            self.reject(KEEP_REQUIRED, "--dry-run=server", "--set", opt)
        require(
            dep == self.deploy("upgrade") and original == self.binding(self.name),
            "upgrade changed identity",
        )
        self.verify()
        self.preview_upgrade()
        self.restart("")
        self.reconnect(external=False)
        self.create_claim("external")
        for opt in ("postgres.existingClaim=external", "postgres.enabled=false"):
            self.reject(STOP_REQUIRED, "--set", opt)
        self.manifest("managed")
        self.verify()
        self.uninstall()
        self.deploy("install", self.name)
        self.verify()
        self.uninstall()
        require(original == self.binding(self.name), "original lost")
        return original

    def ignored_values(self):
        self.rel = "ignored"
        self.deploy("install", "external", legacy=True)
        self.initialize()
        self.reject(KEEP_REQUIRED, "--reuse-values", "--dry-run=server")
        output(*self.k, "annotate", "pvc", self.name, "helm.sh/resource-policy=keep")
        self.reject(
            "complete a managed upgrade",
            "--dry-run=server",
            "--set-string",
            "postgres.existingClaim=" + self.name,
        )
        self.deploy("upgrade")
        self.verify()
        before = self.binding(self.name)
        self.deploy("upgrade", self.name)
        require(before == self.binding(self.name), "same-name handoff lost PVC")
        self.verify()
        self.uninstall()

    def runbook(self, snapshot):
        """Use the operator's commands with a separate Bash and private inventory."""
        self.rel = "ignored"  # also has a retained managed claim from ignored_values()
        self.deploy("install", "probe-postgres")
        self.verify()
        blocks = dict(
            re.findall(
                r"<!-- ([a-z]+) -->\n```bash\n(.*?)\n```",
                (Path(self.chart) / "postgres.md").read_text(),
                re.DOTALL,
            )
        )
        target = "external" if snapshot else "omny-restored-01"
        # local-path has no snapshot driver. Its existing restored B exercises
        # the snapshot consumer and trial without relying on the tar branch.
        steps = [
            "set -euo pipefail\numask 077\ntrap 'echo \"runbook failed at $LINENO\" >&2' ERR",
            "ctx=$1 ns=$2 rel=$3 chart=$4",
            blocks["inspect"],
            """echo 'SELECT token FROM public.is25_marker ORDER BY id;' >> "$dir/check.sql"
sql "$db" < "$dir/check.sql" > "$dir/before.sql.out" """,
            blocks["stop"],
            blocks["target"],
            "target=$5" if snapshot else 'test "$target" = "$5"',
            blocks["helpers"],
            blocks["snapshot"] if snapshot else blocks["archive"] + "\n" + blocks["extract"],
            blocks["destination"],
            blocks["trial"],
        ]
        if not snapshot:
            steps.extend(
                [
                    blocks["switch"],
                    """sql "$db" <<SQL
CREATE TABLE public.post_switch_marker AS SELECT '$6'::text AS token;
SQL
echo 'SELECT token FROM public.post_switch_marker;' >> "$dir/check.sql"
before=$("${k[@]}" get deploy "$db" -o jsonpath='{.metadata.uid}')
if (approved=$dir/source.binding
"""
                    + blocks["active"]
                    + """
) 2>"$dir/refusal"; then exit 1; fi
grep -Fq 'Active PVC differs from approved inventory' "$dir/refusal"
test "$before" = "$("${k[@]}" get deploy "$db" -o jsonpath='{.metadata.uid}')" """,
                    blocks["active"],
                    blocks["offline"],
                    blocks["reinstall"],
                ]
            )
        extra = secrets.token_hex(16)
        with tempfile.TemporaryDirectory() as home:
            output(
                "env",
                "-i",
                "HOME=" + home,
                "PATH=" + os.environ["PATH"],
                "KUBECONFIG=" + os.environ["KUBECONFIG"],
                "bash",
                "--noprofile",
                "--norc",
                "-c",
                "\n".join(steps),
                "runbook",
                self.ctx,
                self.ns,
                self.rel,
                self.chart,
                target,
                extra,
                timeout=420,
            )
        if snapshot:
            print("Snapshot consumer and trial passed on pre-restored PVC")
        else:
            self.claim = target
            self.manifest("external")
            self.ready()
            self.verify()
            require(
                self.sql("SELECT token FROM public.post_switch_marker;") == extra,
                "post-switch data lost",
            )
            print(
                "stale inventory refused; reinstalled",
                self.binding(target),
                "marker hashes",
                *[hashlib.sha256(m.encode()).hexdigest() for m in (self.marker, extra)],
            )
            self.reconnect(external=True)
            require(
                self.sql("SELECT token FROM public.post_switch_marker;") == extra,
                "post-switch data lost after enable",
            )
        self.uninstall()

    def transition(self, original):
        self.rel = "trial"
        self.claim = "probe-postgres"
        with tempfile.TemporaryDirectory() as folder:
            hook = Path(folder) / "prestop"
            hook.write_text("""#!/bin/sh
exec yq eval '(select(.kind=="Deployment") | .spec.template.spec.containers[0].lifecycle.preStop.exec.command) = ["sleep","15"]' -
""")
            hook.chmod(0o700)
            self.deploy("install", self.claim, "--post-renderer", str(hook))
        self.verify()
        self.stop()
        self.reject(
            "target PVC missing", "--set-string", "postgres.existingClaim=absent", live=False
        )
        output(
            *self.k,
            "create",
            "role",
            "observer",
            "--verb=get,list",
            "--resource=deployments.apps,persistentvolumeclaims,secrets",
        )
        output(*self.k, "create", "rolebinding", "observer", "--role=observer", "--user=observer")
        for flags in (("--dry-run=server", "--hide-secret"), ()):
            self.reject(
                'cannot list resource "pods"',
                "--kube-as-user",
                "observer",
                *flags,
                "--set-string",
                "postgres.existingClaim=external",
                live=False,
            )
        self.create_claim("retiring")
        consumer = self.mount("retiring", True)
        output(*self.k, "delete", "pvc", "retiring", "--wait=false")
        require(self.get("pvc", "retiring")["metadata"].get("deletionTimestamp"), "not deleting")
        self.reject(
            "still referenced by a Pod",
            "--set-string",
            "postgres.existingClaim=retiring",
            live=False,
        )
        output(*self.k, "delete", "pod", consumer, "--timeout=90s")
        dest = self.copy("external")
        switch = ("--set-string", "postgres.existingClaim=external")
        self.reject("still referenced by a Pod", *switch, live=False)
        output(*self.k, "delete", "pod", dest, "--timeout=90s")
        self.reject("verify the restored data", *switch, live=False)
        self.reject(
            "verify the restored data",
            *switch,
            "--set-string",
            "postgres.confirmClaimUID=" + original[0],
            live=False,
        )
        trial = copy(self)
        trial.rel = "restore-check"
        trial.deploy("install", "external")
        trial.verify()
        trial.uninstall()
        external = self.binding("external")
        require(external[0] != original[0] and external[2] != original[2], "expected separate copy")
        self.deploy(
            "upgrade", "external", "--set-string", "postgres.confirmClaimUID=" + external[0]
        )
        self.verify()
        self.reject(STOP_REQUIRED, "--set-string", "postgres.existingClaim=")
        self.reject(STOP_REQUIRED, "--set-string", "postgres.existingClaim=probe-postgres")
        self.restart("external")
        self.reconnect(external=True)
        self.uninstall()
        self.deploy("install", "external")
        self.verify()
        self.preview_upgrade()
        self.uninstall()
        require(
            not output(*self.k, "get", "pvc", self.name, "--ignore-not-found", "-o", "name"),
            "extra PVC",
        )
        meta = self.get("pvc", "external")["metadata"]
        require(
            not any("helm.sh" in key for key in meta.get("annotations", {}))
            and "app.kubernetes.io/managed-by" not in meta.get("labels", {}),
            "external PVC adopted",
        )
        require(
            external == self.binding("external") and original == self.binding("probe-postgres"),
            "lost storage",
        )
        print("PASS original", original, "external", external)


if __name__ == "__main__":
    test = Trial(*sys.argv[1:])
    binding = test.managed()
    copy(test).ignored_values()
    test.transition(binding)
    copy(test).first_enable()
    copy(test).runbook(snapshot=True)
    copy(test).runbook(snapshot=False)
