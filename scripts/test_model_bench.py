import json
import unittest

import model_bench as bench


class BenchTests(unittest.TestCase):
    def test_streams(self):
        scores = []
        for stream in bench.CASES:
            missing = 0
            if stream:
                last = stream[0]
                for x in stream[1:]:
                    delta = (x - last) % 1024
                    if 0 < delta < 512:
                        missing += delta - 1
                        last = x
            scores.append(missing)
        self.assertEqual(9, bench.score(json.dumps(scores)))

    def test_review(self):
        inputs = json.loads("[" + bench.REVIEW.split("available):")[-1] + "]")
        mismatches = []
        for short, week, explicit, models in inputs:
            quota = min(short, week)
            actual = ""
            if explicit and explicit in models:
                actual = explicit
            elif quota >= .1:
                order = "HN" if quota >= .25 else "NH"
                actual = next((m for m in order if m in models), "")
            want = ""
            if quota > .1:
                order = explicit or ("HN" if quota > .25 else "NH")
                want = next((m for m in order if m in models), "")
            mismatches.append(int(actual != want))
        self.assertEqual(9, bench.score(json.dumps(mismatches), "review"))

    def test_bad_delivery(self):
        for bad in ("not json", "{}", "null", "[1]", json.dumps([False] * 9)):
            self.assertEqual(0, bench.score(bad))
