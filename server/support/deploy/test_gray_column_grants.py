import unittest

import gray_column_grants as g


class ColumnGrants(unittest.TestCase):
    def test_additions_are_select_only_and_preserve_existing_columns(self):
        rows = ["GRANT USAGE ON *.* TO `reader`@`%`",
                "GRANT SELECT (`quota`, `id`) ON `ztapi`.`users` TO `reader`@`%`"]
        self.assertNotIn("users", g.missing(rows))
        self.assertEqual(set(g.missing(rows)["balance_ledgers"]), set(g.ALLOW["balance_ledgers"]))
        self.assertFalse(any("GRANT OPTION" in s for s in g.statements(g.missing(rows))))
        self.assertEqual(g.statements({"users": ["quota"]}, undo=True), [
            "REVOKE SELECT (`quota`) ON `ztapi`.`users` FROM 'ztapi_support_ro_20261102'@'%';"])

    def test_refuse_write_roles_unknown_shapes_and_unlisted_columns(self):
        for row in ["GRANT SELECT, INSERT ON `ztapi`.* TO `reader`@`%`",
                    "GRANT SELECT ON `ztapi`.* TO `reader`@`%`",
                    "GRANT USAGE ON *.* TO `reader`@`%` WITH GRANT OPTION"]:
            with self.assertRaises(ValueError):
                g.missing([row])
        with self.assertRaises(ValueError):
            g.statements({"users": ["password"]})
