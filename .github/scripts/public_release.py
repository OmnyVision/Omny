"""Publish an allowlisted subset of a stable Omny release, using GitHub CLI."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

SOURCE = "OmnyVision/Omny"
PUBLIC = "OmnyVision/Omny-Releases"
PUBLIC_ID = 1499008352
COMPONENTS = ("agent", "frontend", "gateway", "logs", "migrate", "proxy", "server", "webservice")
SUMS = "SHA256SUMS.txt"


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def gh(repo, *args):
    env = os.environ.copy()
    token = env.pop("OMNY_RELEASES_TOKEN", "")
    if repo == PUBLIC and token:
        env["GH_TOKEN"] = token
    if args[0] == "api":
        result = subprocess.check_output(["gh", "api", f"repos/{repo}{args[1]}"], env=env)
        return json.loads(result)
    subprocess.run(["gh", "release", *args, "--repo", repo], env=env, check=True)


def names_for(tag):
    require(re.fullmatch(r"v(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", tag),
            "Expected a stable tag vMAJOR.MINOR.PATCH")
    suffix = f"{tag[1:]}-linux-amd64"
    return sorted([f"omny-{name}-{suffix}.tar.gz" for name in COMPONENTS]
                  + [f"omny-agent-{suffix}"])


def digest(path):
    sha = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            sha.update(chunk)
    return sha.hexdigest()


def verify_and_filter(folder, names, source):
    assets = {asset["name"]: asset for asset in source["assets"]}
    for name in names + [SUMS]:
        path = folder / name
        require(path.is_file() and not path.is_symlink() and path.stat().st_size > 0,
                f"Missing or empty file: {name}")
        require(name in assets and assets[name].get("digest") == "sha256:" + digest(path),
                f"GitHub digest mismatch: {name}")
    lines = (folder / SUMS).read_text().splitlines()
    result = []
    for name in names:
        line = f"{digest(folder / name)}  {name}"
        require(lines.count(line) == 1, f"Private checksum mismatch: {name}")
        result.append(line)
    (folder / SUMS).write_text("\n".join(result) + "\n")
    return {name: "sha256:" + digest(folder / name) for name in names + [SUMS]}


def matching_draft(release, title, notes):
    # GitHub can return Markdown with CRLF even when we generated LF.
    return (release["draft"] and not release["prerelease"] and release["name"] == title
            and (release["body"] or "").replace("\r\n", "\n") == notes)


def verify_public(release, expected):
    actual = {asset["name"]: asset.get("digest") for asset in release["assets"]}
    require(actual == expected and not release["prerelease"],
            "Unexpected public assets or checksums. Inspect the release before retrying.")


def download_and_verify(folder, tag, names, source):
    patterns = [arg for name in names + [SUMS] for arg in ("--pattern", name)]
    gh(SOURCE, "download", tag, "--dir", str(folder), *patterns)
    return verify_and_filter(folder, names, source)


def check():
    source = gh(SOURCE, "api", "/releases/latest")
    tag = source["tag_name"]
    with tempfile.TemporaryDirectory() as temp:
        expected = download_and_verify(Path(temp), tag, names_for(tag), source)
        print(f"Verified {tag} without publication:", *sorted(expected), sep="\n")


def publish(tag):
    names = names_for(tag)
    if os.getenv("GITHUB_ACTIONS"):
        require(os.getenv("OMNY_RELEASES_TOKEN"), "Set OMNY_RELEASES_TOKEN in Omny Actions secrets")
    repo = gh(PUBLIC, "api", "")
    require(repo["id"] == PUBLIC_ID and repo["full_name"] == PUBLIC and not repo["private"],
            "Unexpected destination repository")
    source = gh(SOURCE, "api", "/releases/latest")
    require(source["tag_name"] == tag and not source["prerelease"] and not source["draft"],
            "Only the latest stable private release can be published")
    if os.getenv("SOURCE_SHA"):
        commit = gh(SOURCE, "api", f"/commits/{tag}")
        require(commit["sha"] == os.environ["SOURCE_SHA"], "Release tag has moved")
    with tempfile.TemporaryDirectory() as temp:
        folder = Path(temp)
        expected = download_and_verify(folder, tag, names, source)
        # Never pass private release notes, Git history, or arbitrary attachments through.
        releases = gh(PUBLIC, "api", "/releases?per_page=100")
        release = next((item for item in releases if item["tag_name"] == tag), None)
        if release and not release["draft"]:
            verify_public(release, expected)
            print("Already published and verified:", release["html_url"])
            return
        title = f"Omny {tag}"
        notes = ("Сборки для Linux x86-64. Для установки агента без Docker скачайте "
                 f"`omny-agent-{tag[1:]}-linux-amd64`. Файлы `.tar.gz` содержат образы Docker. "
                 "Проверьте загруженные файлы по `SHA256SUMS.txt`.\n\n"
                 "[Как скачать сборку и стать контрибьютором](https://github.com/OmnyVision/Omny-Releases#readme)")
        if not release:
            gh(PUBLIC, "create", tag, "--draft", "--target", "main", "--title", title, "--notes", notes)
            release = next(item for item in gh(PUBLIC, "api", "/releases?per_page=100")
                           if item["tag_name"] == tag)
        require(matching_draft(release, title, notes)
                and all(a["name"] in expected for a in release["assets"]),
                "Unrecognized draft. Inspect it manually.")
        gh(PUBLIC, "upload", tag, *(str(folder / n) for n in expected), "--clobber")
        endpoint = f"/releases/{release['id']}"
        draft = gh(PUBLIC, "api", endpoint)
        verify_public(draft, expected)
        require(matching_draft(draft, title, notes),
                "Draft was modified before publication")
        require(gh(SOURCE, "api", "/releases/latest")["id"] == source["id"], "Latest release changed")
        gh(PUBLIC, "edit", tag, "--draft=false", "--latest")
        latest = gh(PUBLIC, "api", "/releases/latest")
        require(latest["id"] == release["id"], "Latest release does not match")
        verify_public(latest, expected)
        print("Published and verified:", latest["html_url"])


if __name__ == "__main__":
    require(len(sys.argv) == 2, "Usage: public_release.py vMAJOR.MINOR.PATCH")
    if sys.argv[1] == "--check":
        check()
    else:
        publish(sys.argv[1])
