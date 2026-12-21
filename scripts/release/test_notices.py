import unittest

import generate_notices


class NoticeGeneratorTests(unittest.TestCase):
    def test_classifies_common_license_texts(self):
        self.assertEqual(generate_notices.classify_license("MIT License\nPermission is hereby granted, free of charge"), "MIT")
        self.assertEqual(generate_notices.classify_license("Apache License\nVersion 2.0, January 2004"), "Apache-2.0")
        self.assertEqual(generate_notices.classify_license("Mozilla Public License Version 2.0"), "MPL-2.0")
        self.assertEqual(generate_notices.classify_license("Redistribution and use in source and binary forms, without modification"), "BSD-2-Clause")
        self.assertEqual(generate_notices.classify_license("Redistribution and use in source and binary forms, neither the name"), "BSD-3-Clause")
        self.assertEqual(generate_notices.classify_license("Permission to use, copy, modify, and/or distribute this software for any purpose with or without fee is hereby granted."), "0BSD")

    def test_fenced_block_escapes_longer_backtick_runs(self):
        block = generate_notices.fenced("text with ```` four backticks")
        self.assertTrue(block.startswith("`````\n"))
        self.assertTrue(block.endswith("\n`````"))

    def test_static_license_sources_are_present(self):
        for filename in set(generate_notices.SPDX_STATIC.values()) | {
            "GPL-2.0.txt",
            "GPL-3.0.txt",
            "LGPL-2.1.txt",
            "Zlib.txt",
            "bzip2-1.0.6.txt",
            "SQLite-blessing.txt",
            "Go-LICENSE.txt",
            "Go-PATENTS.txt",
            "litestream.LICENSE",
        }:
            path = generate_notices.STATIC_LICENSES / filename
            self.assertTrue(path.is_file(), filename)
            self.assertTrue(path.read_text(encoding="utf-8").strip(), filename)


if __name__ == "__main__":
    unittest.main()
