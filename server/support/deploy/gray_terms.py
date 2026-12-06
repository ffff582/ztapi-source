"""Frozen tariff for the dedicated gray token, not the primary channel tariff."""

QUOTE_SHA = "8d4b47cfd89cb0af2407ec972e456d575b778c2e9032ca8c4fdfd64f8bfa7e58"
RATES = dict(input_credit_per_million="0.1", output_credit_per_million="0.5",
             cache_read_credit_per_million="0.01", cache_write_5m_credit_per_million="0.125",
             cache_write_1h_credit_per_million="0.2", group_multiplier="1", cash_per_credit="0.5")
