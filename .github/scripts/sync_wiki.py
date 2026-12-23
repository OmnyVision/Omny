"""Build the Omny GitHub Wiki from OmnyDocs with Python 3.11+."""

import argparse
import re
import shutil
import tomllib
from pathlib import Path
from urllib.parse import quote, unquote, urlsplit

REPO = "https://github.com/OmnyVision/Omny"
MARKER = "<!-- Generated from OmnyDocs. Edit the source via pull request. -->\n"
SPECIAL = {"Home.md", "_Sidebar.md", "_Footer.md"}
IMAGES = {".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".avif"}

# Preserve the original Markdown, including tables, link titles and code examples.
FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})(.*)$")
LINK = re.compile(
    r"(?P<code>(?P<ticks>`+).*?(?P=ticks))"
    r"|(?P<prefix>\]\(\s*|^ {0,3}\[[^\]]+\]:\s*)"
    r"(?P<dest><[^>]+>|(?:[^\s()]+|\([^()\n]*\))+)"
    r"""|(?P<html><(?:img|a)\b[^>]*?\b(?:src|href)=["'])(?P<url>[^"']+)""",
    re.IGNORECASE,
)


def page_name(path):
    if path == Path("README.md"):
        return "Home"
    parts = list(path.with_suffix("").parts)
    if len(parts) == 1:
        parts[0] = parts[0].removeprefix("docs_")
    name = re.sub(r"[\W_]+", "-", "-".join(parts)).strip("-")
    if not name or name.casefold() in {"home", "sidebar", "footer", "pages", "history"}:
        raise ValueError(f"Reserved or empty Wiki name: {path}")
    return name


def rewrite(text, source, root, pages):
    def replace(match):
        if match["code"]:
            return match[0]
        dest = match["dest"] or match["url"]
        url = urlsplit(dest.strip("<>"))
        if url.scheme or url.netloc or not url.path or url.path.startswith("/"):
            return match[0]

        target = (source.parent / unquote(url.path)).resolve()
        if not target.is_relative_to(root) or not target.exists():
            raise ValueError(f"{source.relative_to(root)}: invalid local link {dest}")
        relative = quote(target.relative_to(root).as_posix())
        if target in pages:
            link = f"{REPO}/wiki/{quote(pages[target])}"
        elif target.is_dir():
            link = f"{REPO}/tree/main/{relative}"
        elif target.suffix.lower() in IMAGES:
            link = f"{REPO}/raw/refs/heads/main/{relative}"
        else:
            link = f"{REPO}/blob/main/{relative}"
        if url.query:
            link += "?" + url.query
        if url.fragment:
            link += "#" + url.fragment
        return (match["prefix"] or match["html"]) + link

    output = []
    fence = None
    for line in text.splitlines(keepends=True):
        delimiter = FENCE.match(line)
        if fence:
            if delimiter and delimiter[1].startswith(fence) and not delimiter[2].strip():
                fence = None
        elif delimiter:
            fence = delimiter[1]
        elif not line.startswith(("    ", "\t")):
            line = LINK.sub(replace, line)
        output.append(line)
    return "".join(output)


def build(root):
    docs = root / "OmnyDocs"
    if not (docs / "README.md").is_file():
        raise ValueError("Missing OmnyDocs/README.md")
    files = sorted(docs.rglob("*"))
    if docs.is_symlink() or any(path.is_symlink() for path in files):
        raise ValueError("Symlinks are not supported in OmnyDocs")
    config = tomllib.loads((docs / "wiki.toml").read_text(encoding="utf-8"))
    sections = config.get("sections", {})
    groups = {key: [] for key in sections}
    pages = {}
    seen = {}
    for path in files:
        if path.is_file() and path.suffix.lower() == ".md":
            name = page_name(path.relative_to(docs))
            key = name.casefold()
            if key in seen:
                raise ValueError(f"Duplicate Wiki name: {seen[key]} and {path}")
            seen[key] = path
            pages[path] = name

    result = {}
    for source, name in pages.items():
        path = source.relative_to(docs)
        text = source.read_text(encoding="utf-8")
        heading = re.search(r"^#\s+(.+)$", text, re.MULTILINE)
        label = config.get("titles", {}).get(str(path), heading[1] if heading else path.stem)
        label = label.replace("[", r"\[").replace("]", r"\]")
        entry = f"- [{label}]({REPO}/wiki/{quote(name)})"
        if name == "Home":
            home = entry
        else:
            groups.setdefault(str(path.parent), []).append(entry)
        result[name + ".md"] = rewrite(text, source, root, pages)

    sidebar = [home]
    for folder, entries in groups.items():
        if entries:
            sidebar.extend(["", f"**{sections.get(folder, folder)}**", "", *entries])
    result["_Sidebar.md"] = "\n".join(sidebar) + "\n"
    result["_Footer.md"] = (
        f"[Главная]({REPO}/wiki/Home) · [Исходники документации]({REPO}/tree/main/OmnyDocs)"
        f" · [Сообщить об ошибке]({REPO}/issues/new/choose)\n\n"
        "Wiki обновляется автоматически. Предлагайте изменения через Pull Request в OmnyDocs.\n"
    )
    return result


def install(preview, wiki):
    """Update only generated pages and GitHub's three special pages."""
    if not (wiki / ".git").is_dir() or not all((preview / p).is_file() for p in SPECIAL):
        raise ValueError("Expected complete preview and cloned Wiki")
    managed = set()
    for path in wiki.iterdir():
        if path.is_symlink():
            raise ValueError(f"Unexpected symlink in Wiki: {path}")
        if path.suffix == ".md" and path.is_file():
            with path.open("rb") as stream:
                if stream.readline() == MARKER.encode():
                    managed.add(path.name)
    desired = {path.name for path in preview.glob("*.md")}
    for name in desired - managed - SPECIAL:
        if (wiki / name).exists():
            raise ValueError(f"Refusing to overwrite unmanaged Wiki page: {name}")
    for name in desired:
        shutil.copyfile(preview / name, wiki / name)
    for name in managed - desired:
        (wiki / name).unlink()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("preview", type=Path, help="new directory for generated pages")
    parser.add_argument("--install", action="store_true", help="install an existing preview")
    parser.add_argument("wiki", type=Path, nargs="?", help="local Wiki clone for --install")
    args = parser.parse_args()
    if args.install != bool(args.wiki):
        parser.error("--install requires both a preview and a Wiki clone")
    if args.install:
        install(args.preview, args.wiki)
        return
    pages = build(Path.cwd())
    args.preview.mkdir()
    for name, body in pages.items():
        (args.preview / name).write_text(MARKER + body, encoding="utf-8")
    print(f"Built {len(pages) - 2} pages, sidebar and footer.")


if __name__ == "__main__":
    main()
