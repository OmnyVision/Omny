"""Check network ingest, crash recovery and control outages on disposable services."""

import secrets

from verify.harness.clients import verify_browser
from verify.harness.fixtures import logs_model
from verify.harness.gotest import LogsTests
from verify.harness.ingest import IngestFixture
from verify.harness.project import Project, request, require, workspace


def verify(project, folder):
    project.up("omny-frontend")
    fixture = IngestFixture.start(project, folder)
    LogsTests(fixture.environment()).run("./verify", "TestNetworkIngest", race=False)
    verify_browser(
        project.url("omny-frontend", 80),
        fixture.host,
        fixture.password,
        other_host=fixture.other_host,
    )
    fixture.verify_crash_recovery()
    project.compose("restart", "omny-logs")
    project.up("omny-logs", "logs-secondary")
    env = fixture.environment()
    tests = LogsTests(env)
    tests.run("./verify", "TestAfterRestart", race=False)
    project.compose("stop", "omny-server")
    require(
        request(env["STAGE2_HTTP"], f"/api/v1/logs?hostid={fixture.host}", project.token)[0] == 503,
        "catalogue outage not surfaced",
    )
    tests.run("./verify", "TestControlOutage", race=False)


def main():
    name = "omny-logs2-test-" + secrets.token_hex(4)
    with workspace() as folder, Project(name, folder, logs_model(folder, name)) as project:
        verify(project, folder)


if __name__ == "__main__":
    main()
