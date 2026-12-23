"""Replay v0.2.0 queues on upgrade, and current UUIDs on released receivers."""

import os
import secrets
import shutil
import subprocess
from pathlib import Path

from verify.harness.project import (
    LOG_STAND,
    RELEASE_020,
    ROOT,
    export_revision,
    require,
    run,
    workspace,
)
from verify.scenarios.logs.direct import verify_delivery


def historical_image(component, tag):
    return f"omny-{component.lower()}:{tag}-{RUN_ID}"


RUN_ID = secrets.token_hex(5)


def migrate_logs(project):
    migrations = ROOT / "OmnyLogs/internal/store/migrations"
    sql = ""
    for n in (4, 5, 6):
        sql += next(migrations.glob(f"{n:03}_*.sql")).read_text()
        sql += f"\nINSERT INTO logs_schema_version VALUES ({n});\n"
    project.compose(
        "exec",
        "-T",
        "postgres-logs",
        "psql",
        "-Xq",
        "-U",
        "logs_migrator",
        "-d",
        "omny_logs",
        "-v",
        "ON_ERROR_STOP=1",
        input=sql,
        text=True,
    )
    require(project.logs_sql("SELECT max(version) FROM logs_schema_version") == "6", "pre-upgrade")
    for service in ("logs-migrate", "logs-writer-role") * 2:
        project.compose("run", "--rm", "--no-deps", service)
    require(project.logs_sql("SELECT max(version) FROM logs_schema_version") == "7", "upgrade")
    require(
        project.logs_sql("SELECT count(*) FROM log_receipts WHERE sample_id LIKE 'spool-%'") == "2",
        "lost receipts",
    )


def verify_incompatible_readers(project, config):
    services = config["services"]
    for version, image in [
        (3, services["omny-logs"]["image"]),
        *(
            (item["schema"], historical_image("Logs", item["image_tag"]))
            for item in LOG_STAND["legacy_readers"]
        ),
    ]:
        services["omny-logs"]["image"] = image
        project.configure(config)
        old = subprocess.run(
            [*project.command, "run", "--rm", "--no-deps", "omny-logs"],
            check=False,
            capture_output=True,
            text=True,
            timeout=30,
        )
        require(
            old.returncode
            and f"expected schema version {version}, found 7" in old.stderr + old.stdout,
            "incompatible Logs started",
        )


def verify_server_upgrade(project, migrations: Path) -> None:
    # Match OmnyServer's migrator: sort version names after stripping .up.sql.
    versions = (
        path.name.removesuffix(".up.sql") for path in migrations.glob("*.up.sql") if path.is_file()
    )
    expected = max(versions, default=None)
    require(expected, f"No server migrations found in {migrations}")
    actual = project.sql('SELECT max(version COLLATE "C") FROM schema_migrations')
    require(actual == expected, f"Server upgrade: expected {expected}, found {actual!r}")


def upgrade_pair(project, folder, config):
    services = config["services"]
    project.compose("stop", "omny-logs", "omny-server")
    previous = services["omny-server"]["image"]
    services["omny-server"]["image"] = os.environ["STAND_SERVER_IMAGE"]
    services["logs-migrate"]["image"] = os.environ["STAND_LOGS_IMAGE"]
    project.configure(config)
    project.up("omny-server")
    verify_server_upgrade(project, ROOT / "OmnyServer/internal/store/migrations")
    migrate_logs(project)
    verify_incompatible_readers(project, config)
    services["omny-server"]["image"] = previous
    project.configure(config)
    project.up("omny-server")
    require(
        project.sql(
            "SELECT count(*) FROM pg_constraint WHERE conname IN ('owner_legacy_id','receipt_legacy_id')"
        )
        == "2",
        "lost database fence",
    )
    project.sql("""DO $$ BEGIN
        INSERT INTO sample_owners VALUES (repeat('x',134),'metric');
        RAISE EXCEPTION 'old writer bypassed fence';
        EXCEPTION WHEN check_violation THEN NULL;
        END $$""")
    print("Release Server running with fence, Logs 3, 5 and 6 refused schema 7", flush=True)


def prepare_release(release: Path) -> None:
    revision = subprocess.check_output(
        ["git", "rev-parse", LOG_STAND["release"]["tag"] + "^{commit}"], cwd=ROOT, text=True
    ).strip()
    require(revision == RELEASE_020, "unexpected release")
    export_revision(
        release,
        revision,
        "OmnyAgent",
        "OmnyProxy",
        "OmnyLogs",
        "OmnyServer",
        "OmnyPkg",
        "OmnyProto",
    )
    test = Path("OmnyProxy/internal/spool/ownership_test.go")
    shutil.copy(ROOT / test, release / test)
    run(
        "go",
        "test",
        "-v",
        "-count=1",
        "-run",
        "^TestLegacySpoolRollback$",
        "./internal/spool",
        cwd=release / "OmnyProxy",
    )


def build_image(sources: Path, component: str, tag: str) -> str:
    image = historical_image(component, tag)
    run(
        "docker",
        "build",
        "-t",
        image,
        "-f",
        f"Omny{component}/Dockerfile",
        ".",
        cwd=sources,
        timeout=600,
    )
    return image


def build_receivers(release: Path) -> list[str]:
    for item in LOG_STAND["legacy_readers"]:
        revision, tag = item["revision"], item["image_tag"]
        sources = release / tag
        export_revision(sources, revision, "OmnyLogs", "OmnyPkg", "OmnyProto")
        build_image(sources, "Logs", tag)
    return [
        build_image(release, component, LOG_STAND["release"]["image_tag"])
        for component in ("Server", "Logs")
    ]


def main():
    with workspace() as release:
        os.environ["GOWORK"] = "off"
        os.environ.setdefault("STAND_SERVER_IMAGE", "omny-server:is34")
        os.environ.setdefault("STAND_LOGS_IMAGE", "omny-logs:is34")
        prepare_release(release)
        images = build_receivers(release)
        verify_delivery(clients=release, upgrade=True)
        verify_delivery(receivers=images, after_replay=upgrade_pair)
        print("TestMixedVersionQueues PASS", flush=True)


if __name__ == "__main__":
    main()
