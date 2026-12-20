import copy
import unittest

from deepseek_supplier_feed import ACCOUNTS, generate


def entry(name, inp=0.000008):
    return {"name": name, "platform": "deepseek", "pricing": {
        "billing_mode": "token", "input_price": inp, "output_price": 0.000028,
        "cache_read_price": 0.000002, "image_input_price": 0,
    }, "official_pricing": {"input_price": 0.0000014, "output_price": 0.0000044}}


class SupplierFeedTest(unittest.TestCase):
    def setUp(self):
        self.groups = [{"id": pid, "platform": "deepseek", "rate_multiplier": 0.3,
                        "models": [entry("deepseek-v4-pro"), entry("deepseek-v4.1-flash")]}
                       for pid in sorted(ACCOUNTS.values())]
        self.models = self.groups[-1]["models"]
        self.models.extend([entry("GLM-5.4"), entry("kimi-k3"), entry("qwen3.8-max"),
                            {"name": "deepseek-ocr", "pricing": {"billing_mode": "per_request"}}])

    def test_mixed_cards_keep_source_and_tiers(self):
        model = entry("minimax-m3")
        card = model["pricing"]
        rates = {k: card[k] for k in ("input_price", "output_price", "cache_read_price")}
        model["long_context_basis"] = "whole_request"
        card["intervals"] = [dict(rates, min_tokens=0, max_tokens=512000),
                             dict(rates, min_tokens=512000, max_tokens=None, input_price=0.000016)]
        self.models.append(model)
        feed = generate(self.groups)
        self.assertEqual(feed["version"], 2)
        plans = feed["plans"]
        self.assertEqual(plans[93]["discount"], 0.3)
        mixed = plans[93]["mixed_models"]
        self.assertEqual(set(mixed), {"glm-5.4", "kimi-k3", "qwen3.8-max", "minimax-m3"})
        self.assertEqual(mixed["glm-5.4"]["input_price"], 0.000008)
        self.assertEqual(mixed["minimax-m3"]["intervals"][1]["input_price"], 0.000016)
        self.assertNotIn("deepseek-ocr", plans[93]["models"])
        self.assertFalse(plans[42]["mixed_models"])
        card["intervals"][1]["min_tokens"] += 1
        with self.assertRaises(ValueError):
            generate(self.groups)

    def test_incomplete_and_conflicting_cards_are_rejected(self):
        for key, value in [("cache_read_price", None), ("output_price", 0),
                           ("input_price", float("nan")), ("image_input_price", 1)]:
            with self.subTest(key=key), self.assertRaises(ValueError):
                groups = copy.deepcopy(self.groups)
                groups[-1]["models"][2]["pricing"][key] = value
                generate(groups)
        self.groups[0]["models"][0]["pricing"]["input_price"] *= 2
        with self.assertRaises(ValueError):
            generate(self.groups)


if __name__ == "__main__":
    unittest.main()
