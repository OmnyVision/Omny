import tempfile
import unittest
from pathlib import Path

from sync_wiki import MARKER, REPO, build, install


class WikiTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.docs = self.root / "OmnyDocs"
        self.docs.mkdir()
        self.write("wiki.toml", '[sections]\nsettings = "Настройка"\n')
        self.write("README.md", "# Omny\n")
        self.wiki = self.root / "wiki"
        (self.wiki / ".git").mkdir(parents=True)
        (self.wiki / "Home.md").write_text("Welcome")

    def write(self, name, text):
        path = self.docs / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")
        return path

    def publish(self):
        pages = build(self.root)
        with tempfile.TemporaryDirectory() as temp:
            for name, body in pages.items():
                (Path(temp) / name).write_text(MARKER + body, encoding="utf-8")
            install(Path(temp), self.wiki)
        return {p.name: p.read_bytes() for p in self.wiki.glob("*.md")}

    def test_sidebar_and_links(self):
        self.write("settings/01_Omny.md", "# Сервис\n[Домой](../README.md)")
        self.write("new/sub/guide.md", "# Ещё одна страница")
        self.write("README.md", '[Сервис](settings/01_Omny.md?q=1#тест "Title")')
        pages = build(self.root)
        self.assertIn(f'{REPO}/wiki/settings-01-Omny?q=1#тест "Title"', pages["Home.md"])
        self.assertIn(f"{REPO}/wiki/Home", pages["settings-01-Omny.md"])
        self.assertIn("**Настройка**", pages["_Sidebar.md"])
        self.assertIn(f"[Ещё одна страница]({REPO}/wiki/new-sub-guide)", pages["_Sidebar.md"])
        self.assertIn("_Footer.md", pages)

    def test_assets_references_and_repository_links(self):
        self.write("../server/test.go", "")
        self.write("img/a b.png", "")
        self.write("README.md", """[code](../server/test.go#L1) [dir](../server/)
![image](<img/a b.png>)
[ref]: ../server/test.go
<img src="img/a%20b.png">
""")
        page = build(self.root)["Home.md"]
        self.assertIn(f"{REPO}/blob/main/server/test.go#L1", page)
        self.assertIn(f"{REPO}/tree/main/server", page)
        self.assertIn(f"[ref]: {REPO}/blob/main/server/test.go", page)
        self.assertEqual(page.count(f"{REPO}/raw/refs/heads/main/OmnyDocs/img/a%20b.png"), 2)

    def test_examples_external_links_and_fragments_unchanged(self):
        text = """[a](#anchor) [b](https://example.com/doc.md)
`[example](missing.md)`
````md
```
[example](missing.md)
````
~~~
[example](missing.md)
~~~
    [example](missing.md)
"""
        self.write("README.md", text)
        self.assertEqual(build(self.root)["Home.md"], text)

    def test_add_update_rename_remove_and_repeat(self):
        (self.wiki / "Manual.md").write_text("keep")
        source = self.write("docs_one.md", "one")
        first = self.publish()
        self.assertIn(b"# Omny", first["Home.md"])
        self.assertEqual(first, self.publish())
        source.write_text("changed")
        self.assertIn(b"changed", self.publish()["one.md"])
        source = source.rename(self.docs / "docs_two.md")
        renamed = self.publish()
        self.assertNotIn("one.md", renamed)
        self.assertIn(b"/wiki/two", renamed["_Sidebar.md"])
        source.unlink()
        final = self.publish()
        self.assertNotIn("two.md", final)
        self.assertNotIn(b"/wiki/two", final["_Sidebar.md"])
        self.assertEqual(final["Manual.md"], b"keep")

    def test_invalid_links_do_not_publish(self):
        original = self.publish()
        for target in ["missing.md", "../../outside", "../%2e%2e/outside"]:
            self.write("README.md", f"[bad]({target})")
            with self.assertRaisesRegex(ValueError, "invalid local link"):
                self.publish()
            self.assertEqual((self.wiki / "Home.md").read_bytes(), original["Home.md"])

    def test_reserved_names_and_collisions(self):
        self.write("docs_case.md", "a")
        for name in ["CASE.md", "Home.md", "_Sidebar.md", "_Footer.md"]:
            path = self.write(name, "b")
            with self.assertRaises(ValueError):
                build(self.root)
            path.unlink()

    def test_manual_page_conflict(self):
        (self.wiki / "guide.md").write_text("manual")
        self.write("guide.md", "new")
        with self.assertRaisesRegex(ValueError, "unmanaged"):
            self.publish()
        self.assertEqual((self.wiki / "Home.md").read_text(), "Welcome")

    def test_symlinks_are_rejected(self):
        (self.wiki / "Home.md").unlink()
        (self.wiki / "Home.md").symlink_to(self.docs / "README.md")
        with self.assertRaisesRegex(ValueError, "symlink"):
            self.publish()
        (self.docs / "alias.md").symlink_to(self.docs / "README.md")
        with self.assertRaisesRegex(ValueError, "Symlinks"):
            build(self.root)

    def test_missing_home_is_an_error(self):
        (self.docs / "README.md").unlink()
        with self.assertRaisesRegex(ValueError, "Missing"):
            build(self.root)
