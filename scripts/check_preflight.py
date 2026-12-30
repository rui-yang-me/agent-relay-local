"""Six isolated CLI clients, mock agy only. Run with an explicit candidate binary."""
import concurrent.futures
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

MOCK = """#!/usr/bin/env python3
import json, os, sys, time
cmd = sys.argv[1]
assert cmd in ('models', 'usage')
with open(os.path.join(os.environ['RELAY_HOME'], 'calls'), 'a') as f:
    print(cmd, file=f)
time.sleep(.6)
if cmd == 'models':
    print('gemini-helium-high\\ngemini-4-neon-high')
else:
    buckets = [dict(window=w, remaining_fraction=.8, reset_time='2099-11-23T20:00:00Z')
               for w in ('weekly', '5h')]
    group = dict(name='Gemini Models', buckets=buckets)
    print(json.dumps(dict(status='SUCCESS', command=dict(data=dict(groups=[group])))))
"""


def main():
    candidate = Path(sys.argv[1]).resolve(strict=True)
    with tempfile.TemporaryDirectory(dir='/tmp') as home:
        root = Path(home)
        exe = root / 'agy'
        exe.write_text(MOCK)
        exe.chmod(0o700)
        env = dict(HOME=home, RELAY_HOME=home,
                   PATH=home + os.pathsep + str(Path(sys.executable).parent) + ':/usr/bin:/bin')

        def plan(_):
            data = subprocess.check_output([candidate, 'plan', '-kind', 'standard', 'local check'],
                                           cwd=home, env=env, timeout=15)
            return json.loads(data)['model']

        with concurrent.futures.ThreadPoolExecutor(6) as pool:
            results = list(pool.map(plan, range(6)))
        counts = root / 'calls'
        print(results, counts.read_text().splitlines())
        if len(set(results)) != 1 or sorted(counts.read_text().splitlines()) != ['models', 'usage']:
            raise RuntimeError('live discovery not shared')
        plan(0)
        if sorted(counts.read_text().splitlines()) != ['models'] * 2 + ['usage'] * 2:
            raise RuntimeError('unexpected response reuse')


if __name__ == '__main__':
    main()
