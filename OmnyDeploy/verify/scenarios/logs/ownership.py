"""Two disposable databases. Never use a developer DSN."""

import json
import os
import secrets

from backup.logs_pair import backup, restore, state_queries
from verify.harness.fixtures import logs_model
from verify.harness.gotest import LogsTests
from verify.harness.ingest import IngestFixture
from verify.harness.project import (
    Project,
    require,
    workspace,
)
from verify.harness.transfer import TransferTool


def check_metadata(project, state):
    queries = state_queries(legacy=False)
    for service, query in (("postgres", project.sql), ("postgres-logs", project.logs_sql)):
        require(
            json.loads(query(queries[service])) == state[service], f"{service}: metadata mismatch"
        )


def recovery(project, folder, config):
    project.compose("stop", "omny-logs", "logs-secondary", "omny-server")
    project.sql(
        "UPDATE logs_route SET mode='paused',hold_host_deletes=true,retention_enabled=false"
    )
    project.logs_sql("UPDATE logs_transfer_gate SET paused=true")
    transfer = TransferTool(project, folder)
    for mode in ("rollback-verify", "rollback-apply"):
        transfer.run(mode, error="legacy rollback blocked by extended log IDs")
    pair = folder / "pair"
    backup(project.command, pair)
    state = json.loads((pair / "pair.json").read_text())["state"]
    require(state["postgres-logs"]["extended_receipts"] == 2, "missing exclusive receipts")
    check_metadata(project, state)
    name = project.name + "-restore"
    with Project(
        name, folder, json.loads(json.dumps(config).replace(project.name, name))
    ) as target:
        restore(target.command, pair)
        target.up("postgres", "postgres-logs")
        check_metadata(target, state)
        require(
            target.sql("SELECT ownership_generation FROM logs_route")
            == state["postgres"]["ownership_generation"],
            "generation lost",
        )
        require(
            target.sql("SELECT kind FROM sample_owners WHERE sample_id='background'") == "vm_log",
            "lost reservation",
        )
        require(
            target.logs_sql("SELECT count(*) FROM log_receipts WHERE octet_length(sample_id)>128")
            == "2",
            "lost extended receipts",
        )
        require(target.logs_sql("SELECT paused FROM logs_transfer_gate") == "t", "restored gate")
        require(
            target.logs_sql("SELECT count(*) FROM log_claim_scope") == "0", "restored authority"
        )
        print("Rollback blocked, pair restored with gate closed and ownership intact", flush=True)


def main():
    name = "omny-ownership-" + secrets.token_hex(5)
    with workspace() as folder:
        config = logs_model(folder, name)
        services = config["services"]
        for key in ("logs-secondary", "logs-migrate", "omny-logs"):
            services[key]["image"] = os.getenv("STAND_LOGS_IMAGE", "omny-logs:is34")
        services["omny-server"]["image"] = os.getenv("STAND_SERVER_IMAGE", "omny-server:is34")
        with Project(name, folder, config) as project:
            fixture = IngestFixture.start(project, folder)
            tests = LogsTests(fixture.environment())
            tests.run("./verify", "TestNetworkIngest")
            fixture.verify_crash_recovery()
            project.compose("stop", "omny-logs", "logs-secondary")
            output = tests.run(
                "./internal/ingest",
                "TestOwnershipFence",
                "TestClaimOnlyOutage",
                "TestMixedOwnershipBatch",
                "TestLegacyResolutionRecovery",
                "TestStaleResolution",
                "TestSynchronousClaimAcrossTransfer",
                "TestClaimQueueQuota",
            )
            require(
                output.count("--- PASS: TestMixedOwnershipBatch/TestConcurrentOwnership ") == 1,
                "exclusive ID race",
            )
            project.up("omny-logs", "logs-secondary")
            tests = LogsTests(fixture.environment())
            tests.run("./verify", "TestCommitBeforeLostACK", "TestAfterRestart")
            recovery(project, folder, config)


if __name__ == "__main__":
    main()
