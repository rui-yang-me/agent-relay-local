"""Check the candidate verifier with real local images, no model and no network.

Run from the Relay checkout: python3 scripts/check_verify.py CANDIDATE GO_IMAGE PYTHON_IMAGE
"""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


def main(exe, go_image, python_image):
    binary = Path(exe).resolve(strict=True)
    go = dict(image=go_image, files=["go.mod", "gatecheck.go", "gatecheck_test.go"],
              build=["go", "test", "-c", "-o", "gate.test", "."],
              test=["./gate.test", "-test.v"], format="go")
    py = dict(image=python_image, files=["scripts/model_bench.py", "scripts/test_model_bench.py"],
              build=["python3", "-m", "py_compile", "scripts/model_bench.py"],
              test=["python3", "-m", "unittest", "discover", "-s", "scripts"], format="unittest")

    def check(label, plan, expected):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, "plan.json")
            path.write_text(json.dumps(plan))
            run = subprocess.run([binary, "verify", path], env=dict(os.environ, RELAY_HOME=tmp),
                                 text=True, capture_output=True, timeout=500)
            if (run.returncode == 0) != expected or (expected and '"Outcome":"pass"' not in run.stdout):
                raise RuntimeError((label, run.returncode, run.stdout, run.stderr))
            print(label, "pass" if expected else "blocked")

    check("go", go, True)
    check("python", py, True)
    check("zero", dict(py, test=py["test"] + ["-p", "none.py"]), False)
    check("skip", dict(py, test=["python3", "-c", 'print("Ran 1 test in 0.1s\\nOK (skipped=1)")']), False)
    check("missing tool", dict(py, build=["no-such-compiler"]), False)
    check("build cannot attest tests", dict(py, build=["python3", "-c", 'print("Ran 1 test in 0.1s\\nOK")'],
                                            test=["python3", "-V"]), False)
    check("exit overrides output", dict(py, test=["python3", "-c", 'print("Ran 1 test in 0.1s\\nOK");exit(1)']), False)
    check("overflow", dict(py, test=["python3", "-c", 'print("X"*35000)']), False)


if __name__ == "__main__":
    main(*sys.argv[1:])
