"""Regression tests for the local paper account."""
import json
import tempfile
import unittest
import uuid
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from market import MarketLedger, TradeError


class MarketTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.database = Path(tmp.name) / "account.sqlite3"
        self.catalog = Path(tmp.name) / "markets.json"
        self.catalog.write_text(json.dumps([{"id": "brazil", "yes": 24}, {"id": "france", "yes": 12}]))
        self.ledger = MarketLedger(self.database, self.catalog)

    def order(self, **fields):
        return {**dict(request_id=str(uuid.uuid4()), market="brazil", side="yes",
                       action="buy", quantity=10), **fields}

    def test_prices_sales_and_persistence(self):
        self.assertEqual(self.ledger.get(), {"cash": 100_000, "trades": []})
        first = self.order()
        self.ledger.trade(first)
        sale = self.ledger.trade(self.order(action="sell", quantity=3))
        self.assertEqual(sale["cash"], 100_000 - 7 * 24)
        bought = self.ledger.trade(self.order(side="no", quantity=2))
        self.assertEqual(bought["cash"], 100_000 - 7 * 24 - 2 * 76)
        latest = bought["trades"][0]
        self.assertEqual((latest["price"], latest["total"], latest["side"]), (76, 152, "no"))
        self.assertIsInstance(latest["at"], int)
        self.assertEqual(bought["trades"][-1]["id"], first["request_id"])
        after_restart = MarketLedger(self.database, self.catalog)
        self.assertEqual(after_restart.get(), bought)
        self.assertEqual(after_restart.trade(first), bought)
        with self.assertRaises(TradeError) as reused:
            after_restart.trade({**first, "quantity": 4})
        self.assertEqual(reused.exception.status, 409)
        for fields in ({"quantity": 8}, {"market": "france", "quantity": 1}, {"side": "no", "quantity": 3}):
            with self.subTest(fields=fields), self.assertRaises(TradeError):
                after_restart.trade(self.order(action="sell", **fields))
        self.assertEqual(after_restart.get(), bought)

    def test_malformed_orders_leave_empty_account(self):
        for fields in ({"market": []}, {"market": "absent"}, {"side": "long"}, {"action": "hold"},
                       {"quantity": True}, {"quantity": 1.5}, {"quantity": 0}, {"quantity": 10_001},
                       {"request_id": ""}, {"request_id": 42}, {"extra": True}):
            with self.subTest(fields=fields), self.assertRaises(TradeError):
                self.ledger.trade(self.order(**fields))
        self.assertEqual(self.ledger.get(), {"cash": 100_000, "trades": []})

    def test_simultaneous_buys_and_retries(self):
        # Either buy can use 96,000 cents. The account cannot fund both.
        orders = [self.order(quantity=4_000), self.order(quantity=4_000)]
        def attempt(order):
            try:
                return self.ledger.trade(order)
            except TradeError:
                return None
        with ThreadPoolExecutor(max_workers=4) as pool:
            results = list(pool.map(attempt, orders * 2))
        self.assertEqual(results.count(None), 2)
        portfolio = self.ledger.get()
        self.assertEqual((portfolio["cash"], len(portfolio["trades"])), (4_000, 1))
        self.assertTrue(all(result is None or result == portfolio for result in results))


if __name__ == "__main__":
    unittest.main()
