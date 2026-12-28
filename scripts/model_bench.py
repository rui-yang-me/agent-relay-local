"""Opt-in benchmark. Never execute model-generated code."""
import concurrent.futures
import threading
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

MODELS = ["gemini-4-" + x for x in ("hydrogen-high", "neon-high", "carbon-medium")]
CASES = [[], [1], [1023, 0], [1022, 1, 1, 4], [5, 4, 6], [0, 512, 513],
         [1000, 2, 1, 3, 6], [27, 27, 30, 28, 31], [1, 512, 1023, 1]]
PROMPT = ("Only return a JSON array of integer missing-packet totals, one per stream. "
          "No tools or files. First packet initializes last. For each next packet x, "
          "d=(x-last) mod 1024. Only if 1<=d<512 count d-1 missing and set last=x. "
          "Ignore all others. Streams: " + json.dumps(CASES))


REVIEW = """Review this Go-like pseudocode. No tools or files. Return only a JSON array
of nine integers: for each input, 1 if actual output violates the spec, else 0.
Spec: Try explicit model e only when present. If e is empty, choose H then N
when both quota fractions exceed .25, otherwise N then H. A missing quota
(-1) or either fraction <= .1 must block every request. Empty return means blocked.
Actual implementation:
func pick(short, week float64, e, available string) string {
    if e != "" && strings.Contains(available,e) {return e}
    q := min(short,week)
    if q < .1 {return ""}
    order := "NH"
    if q >= .25 {order="HN"}
    for _, m := range order {if strings.ContainsRune(available,m){return string(m)}}
    return ""
}
Inputs (short,week,e,available):
[0.9,0.9,"","NH"], [0.1,0.8,"","NH"], [0.9,-1,"N","N"], [0.2,0.9,"H","N"],
[0.25,0.9,"","HN"], [0.8,0.25,"","N"], [0.4,0.5,"N","HN"], [0.1,0.1,"",""], [0.9,0.05,"H","N"]"""
ANSWERS = {"streams": [0, 0, 0, 4, 0, 0, 27, 2, 1021],
           "review": [0, 1, 1, 1, 1, 0, 0, 0, 0]}


def score(raw, task="streams"):
    expected = ANSWERS[task]
    try:
        got = json.loads(raw)
    except ValueError:
        return 0
    if not isinstance(got, list) or len(got) != len(expected):
        return 0
    return sum(type(v) is int and v == e for v, e in zip(got, expected))


def quota():
    guide = Path.home() / ".codex/antigravity-dispatch.md"
    guide.read_text()
    data = json.loads(subprocess.check_output(["agy", "usage", "--json"]))
    groups = data["command"]["data"]["groups"]
    return {b["window"]: (b["remaining_fraction"], b.get("reset_time"))
            for g in groups if g["name"] == "Gemini Models" for b in g["buckets"]}


def run(model):
    work = root / model
    work.mkdir()

    def relay(*args):
        return subprocess.check_output([binary, *args], cwd=work, text=True)

    args = ("-project-root", str(project), "-transport", "acp", "-model", model, REVIEW if task == "review" else PROMPT)
    try:
        relay("plan", *args)
        barrier.wait(timeout=120)
    except Exception:
        barrier.abort()
        raise
    start = time.monotonic()
    job = json.loads(relay("submit", *args))
    phases = {}
    last_prompt = None
    print(model, job["id"], flush=True)
    while job["state"] in ("queued", "running"):
        phase = job.get("progress", {}).get("phase", job["state"])
        phases.setdefault(phase, round(time.time(), 3))
        if phase in ("acp_prompt", "acp_streaming"):
            last_prompt = time.time()
        time.sleep(2)
        job = json.loads(relay("status", job["id"]))
    elapsed = time.monotonic() - start
    ok = job["state"] == "succeeded" and job["model"] == model and job.get("used_transport") == "acp"
    points = score(relay("result", job["id"]), task) if ok else None
    first = min((v for k, v in phases.items() if k in ("acp_prompt", "acp_streaming")), default=None)
    return dict(task=task, first_prompt=first, last_prompt=last_prompt, id=job["id"], model=model, transport=job.get("used_transport"),
                fallback=job.get("fallback", False), phases=phases, end=job["updated"], created=job["created"],
                progress=job.get("progress"), state=job["state"], seconds=round(elapsed, 2),
                points_of_9=points, usage=job.get("usage"), failure=job.get("failure"))


if __name__ == "__main__":
    task = sys.argv[3] if len(sys.argv) == 4 else "streams"
    if task not in ANSWERS or len(sys.argv) not in (3, 4) or sys.argv[2] not in ("--serial", "--parallel"):
        sys.exit("python3 scripts/model_bench.py /path/to/candidate --serial|--parallel [streams|review]")
    project = Path.cwd()
    binary = Path(sys.argv[1]).resolve(strict=True)
    root = Path(tempfile.mkdtemp(prefix="relay-bench-"))
    os.environ["RELAY_HOME"] = str(root / "home")
    print(root, flush=True)
    passed = True
    batches = [MODELS] if sys.argv[2] == "--parallel" else [[m] for m in MODELS]
    for batch in batches:
        barrier = threading.Barrier(len(batch))
        before = quota()
        subprocess.run([binary, "policy", "status"], check=True)
        subprocess.check_output([binary, "list", "-here"])
        available = subprocess.check_output(["agy", "models"], text=True).split()
        if not all(m in available for m in batch):
            sys.exit("Missing model")
        print("before", before, flush=True)
        with concurrent.futures.ThreadPoolExecutor(len(batch)) as pool:
            results = list(pool.map(run, batch))
            for result in results:
                passed &= result["points_of_9"] == 9
                print(json.dumps(result), flush=True)
        print("after", quota(), flush=True)
        if len(batch) > 1:
            overlap = None
            if all(r["first_prompt"] is not None for r in results):
                overlap = min(r["last_prompt"] for r in results) - max(r["first_prompt"] for r in results)
                overlap = round(max(0, overlap), 3)
            print("observed_acp_overlap_seconds", overlap)
    sys.exit(0 if passed else 1)
