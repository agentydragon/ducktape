from decimal import ROUND_HALF_UP, Decimal

from finance.augur.sim.money import USD


def usd_quanta(value: Decimal | float | int) -> str:
    return str(int((Decimal(str(value)) / USD.quantum).to_integral_value(rounding=ROUND_HALF_UP)))


def dollars(amount: Decimal | int | str) -> int:
    """Return an exact USD amount as integer quanta."""
    return USD.quanta(Decimal(amount))
