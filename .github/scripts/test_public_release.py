"""Offline publication checks. No GitHub credentials or live uploads."""
import unittest
from pathlib import Path
from unittest.mock import patch

import public_release as pub


class Publication(unittest.TestCase):
    def setUp(self):
        env = patch.dict(pub.os.environ, {"GITHUB_ACTIONS": "true", "OMNY_RELEASES_TOKEN": "test",
                                          "SOURCE_SHA": "source-sha"})
        env.start()
        self.addCleanup(env.stop)
        self.tag = "v0.2.0"
        self.names = pub.names_for(self.tag)
        self.source = dict(tag_name=self.tag, id=1, assets=[], draft=False, prerelease=False)
        self.draft = None
        self.corrupt = False
        self.bad_upload = False
        self.uploads = 0

    def fake_gh(self, repo, command, *args):
        if repo == pub.SOURCE:
            if command == "api":
                return self.source if args[0] == "/releases/latest" else {"sha": "source-sha"}
            self.assertEqual(command, "download")
            self.assertEqual(set(args[3::2]), {"--pattern"})
            self.assertEqual(set(args[4::2]), set(self.names + [pub.SUMS]))
            folder = Path(args[2])
            files = [folder / n for n in self.names + ["omny-deploy-0.2.0.tar.gz", "private.txt"]]
            for f in files:
                f.write_text(f.name)
            sums = folder / pub.SUMS
            sums.write_text("".join(f"{pub.digest(f)}  {f.name}\n" for f in files))
            self.source["assets"] = [dict(name=f.name, digest="sha256:" + pub.digest(f))
                                     for f in files + [sums]]
            if self.corrupt:
                files[0].write_text("tampered")
            return
        self.assertEqual(repo, pub.PUBLIC)
        if command == "api":
            if not args[0]:
                return dict(id=pub.PUBLIC_ID, full_name=pub.PUBLIC, private=False)
            if args[0].startswith("/releases?"):
                return [self.draft] if self.draft else []
            return self.draft
        self.assertEqual(args[0], self.tag)
        if command == "create":
            self.assertIn("--draft", args)
            self.draft = dict(id=2, tag_name=self.tag, name=args[args.index("--title")+1],
                              body=args[args.index("--notes")+1].replace("\n", "\r\n"), prerelease=False,
                              draft=True, assets=[], html_url="mock")
        elif command == "upload":
            self.uploads += 1
            self.assertTrue(self.draft["draft"])
            paths = [Path(p) for p in args[1:-1]]
            self.assertEqual({p.name for p in paths}, set(self.names + [pub.SUMS]))
            self.assertEqual(len(paths), 10)
            self.assertEqual(len(paths[-1].read_text().splitlines()), 9)
            self.assertNotIn("private", paths[-1].read_text())
            self.draft["assets"] = [dict(name=p.name, digest="sha256:" + pub.digest(p)) for p in paths]
            if self.bad_upload:
                self.draft["assets"].pop()
        else:
            self.assertEqual(command, "edit")
            self.assertIn("--draft=false", args)
            self.draft["draft"] = False

    def run_publisher(self):
        with patch.object(pub, "gh", self.fake_gh):
            pub.publish(self.tag)

    def test_only_approved_files_and_no_republication(self):
        self.run_publisher()
        self.run_publisher()
        self.assertFalse(self.draft["draft"])
        self.assertEqual(self.uploads, 1)

    def test_partial_upload_stays_draft_and_can_resume(self):
        self.bad_upload = True
        with self.assertRaises(SystemExit):
            self.run_publisher()
        self.assertTrue(self.draft["draft"])
        self.bad_upload = False
        self.run_publisher()
        self.assertFalse(self.draft["draft"])

    def test_bad_checksum_blocks_publication(self):
        self.corrupt = True
        with self.assertRaises(SystemExit):
            self.run_publisher()
        self.assertIsNone(self.draft)

    def test_reject_unsafe_and_unstable_tags(self):
        for tag in ("v0.2.0-beta.1", "main", "../abc", "v0.2.0;cmd", "v0.1.0"):
            self.tag = tag
            with self.assertRaises(SystemExit):
                self.run_publisher()
        self.assertIsNone(self.draft)


if __name__ == "__main__":
    unittest.main()
