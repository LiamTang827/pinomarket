"""A single local paper-trading account, priced in integer demo cents."""
from contextlib import closing
import json
import sqlite3
import time
import uuid


STARTING_CASH = 100_000


class TradeError(ValueError):
    def __init__(self, message, status=400):
        super().__init__(message)
        self.status = status


def portfolio(connection):
    trades = [dict(row) for row in connection.execute(
        "SELECT id, market, side, action, quantity, price, total, at "
        "FROM trades ORDER BY seq DESC"
    )]
    cash = STARTING_CASH + sum(
        trade["total"] if trade["action"] == "sell" else -trade["total"]
        for trade in trades
    )
    return {"cash": cash, "trades": trades}


class MarketLedger:
    def __init__(self, database, catalog):
        self.database = database
        self.prices = {}
        for market in json.loads(catalog.read_text(encoding="utf-8")):
            market_id, yes = market["id"], market["yes"]
            if (not isinstance(market_id, str) or not market_id or market_id in self.prices
                    or type(yes) is not int or not 0 <= yes <= 100):
                raise ValueError("模拟市场目录含有无效或重复的报价。")
            self.prices[market_id] = yes
        with closing(self.connect()) as connection:
            connection.execute(
                "CREATE TABLE IF NOT EXISTS trades ("
                "seq INTEGER PRIMARY KEY, id TEXT UNIQUE NOT NULL, market TEXT NOT NULL, "
                "side TEXT NOT NULL, action TEXT NOT NULL, quantity INTEGER NOT NULL, "
                "price INTEGER NOT NULL, total INTEGER NOT NULL, at INTEGER NOT NULL)"
            )

    def connect(self):
        connection = sqlite3.connect(self.database, timeout=10)
        connection.row_factory = sqlite3.Row
        return connection

    def get(self):
        with closing(self.connect()) as connection:
            return portfolio(connection)

    def trade(self, order):
        if not isinstance(order, dict) or set(order) != {
                "market", "side", "action", "quantity", "request_id"}:
            raise TradeError("请提供市场、方向、买卖操作、数量和请求编号。")
        request_id = order["request_id"]
        try:
            parsed = uuid.UUID(request_id) if isinstance(request_id, str) else None
        except ValueError:
            parsed = None
        if parsed is None or parsed.version != 4 or str(parsed) != request_id.lower():
            raise TradeError("交易请求编号须为 UUID v4。")
        trade_id = str(parsed)
        market, side, action, quantity = (order[k] for k in ("market", "side", "action", "quantity"))
        if not isinstance(market, str) or side not in ("yes", "no") or action not in ("buy", "sell"):
            raise TradeError("请选择有效的市场、方向和买卖操作。")
        if type(quantity) is not int or not 1 <= quantity <= 10_000:
            raise TradeError("数量须为 1 至 10,000 的整数。")

        with closing(self.connect()) as connection, connection:
            # Serialize the balance check and append, including concurrent retries.
            connection.execute("BEGIN IMMEDIATE")
            existing = connection.execute(
                "SELECT market, side, action, quantity FROM trades WHERE id = ?", (trade_id,)
            ).fetchone()
            if existing is not None:
                if tuple(existing) != (market, side, action, quantity):
                    raise TradeError("这个请求编号已用于另一笔交易。", 409)
                return portfolio(connection)
            if market not in self.prices:
                raise TradeError("找不到这个模拟市场。")
            price = self.prices[market] if side == "yes" else 100 - self.prices[market]
            total = price * quantity
            current = portfolio(connection)
            if action == "buy":
                if total > current["cash"]:
                    raise TradeError("模拟余额不足。")
            else:
                shares = sum(
                    trade["quantity"] if trade["action"] == "buy" else -trade["quantity"]
                    for trade in current["trades"]
                    if trade["market"] == market and trade["side"] == side
                )
                if quantity > shares:
                    raise TradeError("这个市场和方向的持仓不足。")
            trade = dict(id=trade_id, market=market, side=side, action=action,
                         quantity=quantity, price=price, total=total, at=time.time_ns() // 1_000_000)
            connection.execute(
                "INSERT INTO trades (id, market, side, action, quantity, price, total, at) "
                "VALUES (:id, :market, :side, :action, :quantity, :price, :total, :at)", trade
            )
            current["cash"] += total if action == "sell" else -total
            current["trades"].insert(0, trade)
            return current
