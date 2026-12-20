"""One restore writer per Docker daemon and target, with no application network."""

import contextlib
import secrets
import sys

if __package__:
    from .restore_plan import KEYS, OWNER, PGDATA, PROJECT, inventory, render, run
else:
    from restore_plan import KEYS, OWNER, PGDATA, PROJECT, inventory, render, run

GUARD = """test -n "$PGDATA" && test -d "$PGDATA" || exit 1
entries=$(ls -A "$PGDATA" && printf .) || exit 1
test "$entries" = . || exit 1"""
EXTRACT = (
    GUARD
    + '''
tar -xf - -C "$PGDATA"
chown -R postgres:postgres "$PGDATA"'''
)


@contextlib.contextmanager
def temporary_container(name, token):
    try:
        yield [
            "--name",
            name,
            "--label",
            f"{OWNER}={token}",
            "--network",
            "none",
            "--pull",
            "never",
        ]
    finally:
        original = sys.exception()
        try:
            ids = run(
                [
                    "docker",
                    "ps",
                    "-aq",
                    "--no-trunc",
                    "--filter",
                    f"name=^/{name}$",
                    "--filter",
                    f"label={OWNER}={token}",
                ],
                "restore cleanup",
            )
            if ids:
                run(["docker", "rm", "-fv", *ids.splitlines()], f"cleanup {name}")
        except RuntimeError as error:
            if original is None:
                raise
            reason = str(original) if isinstance(original, RuntimeError) else "restore interrupted"
            raise RuntimeError(f"{reason}; cleanup failed for {name}: {error}") from None


def helper(db, token, archive=None):
    action = "extract" if archive else "check empty"
    with temporary_container(f"omny-restore-{token}-{db.service}", token) as args:
        command = [
            "docker",
            "run",
            "--rm",
            "-i",
            *args,
            "--mount",
            f"type=volume,source={db.volume},target={PGDATA},volume-nocopy",
            "--env",
            f"PGDATA={PGDATA}",
            "--entrypoint",
            "sh",
            db.image,
            "-ec",
            EXTRACT if archive else GUARD,
        ]
        kwargs = {"stdin": archive} if archive else {}
        run(
            command, f"{action} {db.service} {db.volume}", timeout=3600 if archive else 60, **kwargs
        )


def admit(compose, target, token=None):
    if render(compose) != target:
        raise RuntimeError("target plan changed")
    return inventory(compose, target, token)


def restore_archives(compose, archives):
    target = render(compose)
    project = target.project
    token = secrets.token_hex(16)
    lock = f"omny-restore-lock-{project}"
    affected = []
    try:
        images = inventory(compose, target)
        with temporary_container(lock, token) as args:
            run(
                [
                    "docker",
                    "create",
                    *args,
                    "--tmpfs",
                    PGDATA,
                    "--entrypoint",
                    "true",
                    target.databases[0].image,
                ],
                f"reserve {lock} (check concurrent restore and local image)",
            )
            if images != admit(compose, target):
                raise RuntimeError("database image changed")
            for db in target.databases:
                affected.append(db.volume)
                run(
                    [
                        "docker",
                        "volume",
                        "create",
                        "--driver",
                        "local",
                        "--label",
                        f"{OWNER}={token}",
                        "--label",
                        f"{PROJECT}={project}",
                        "--label",
                        f"com.docker.compose.volume={KEYS[db.service]}",
                        db.volume,
                    ],
                    f"create {db.service} {db.volume}",
                )
            identities = admit(compose, target, token)
            for db in target.databases:
                if identities[db.volume][1] != images[db.volume][1]:
                    raise RuntimeError(f"{db.service}: database image changed")
                helper(db, token)
            for db in target.databases:
                if identities != admit(compose, target, token):
                    raise RuntimeError(f"{db.service}: volume changed")
                helper(db, token, archives[db.service])
    except (
        RuntimeError,
        KeyboardInterrupt,
        ValueError,
        TypeError,
        KeyError,
        AttributeError,
    ) as exc:
        reason = (
            str(exc) if isinstance(exc, RuntimeError) else "interrupted or invalid Docker inventory"
        )
        if affected:
            reason += (
                f"; incomplete target {', '.join(affected)}; keep offline and use a new project"
            )
        raise RuntimeError(f"restore target {project}: {reason}") from None
