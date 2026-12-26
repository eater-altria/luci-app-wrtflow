"""Require every discovered daemon test and the complete boundary overlay."""
from collections import Counter
from pathlib import Path
import json

BOUNDARY = {
    'TestBackupLimit', 'TestBackupLimitWorker', 'TestF07Limit', 'TestF07LimitPaths',
    'TestF07LimitStageRestart', 'TestF07LimitQuotaRecovery',
}
DAMAGE = {
    'TestF17Interrupted', 'TestF17Recovery', 'TestF17ConsecutiveDays',
    'TestF17PendingGuards', 'TestF18PendingVersion', 'TestF18DamageHints',
}


def verify(stream, expected, allowed_skips=frozenset()):
    passed, skipped = set(), set()
    stats = Counter()
    for item in map(json.loads, stream):
        if item.get('Package') != 'wrtflow/daemon':
            continue
        name, result = item.get('Test'), item['Action']
        if result == 'fail':
            raise ValueError(f'Go failure: {name}')
        if not name or result not in ('pass', 'skip'):
            continue
        sub = '/' in name
        stats['sub' if sub else 'top', result] += 1
        if result == 'skip':
            skipped.add(name)
        elif not sub:
            passed.add(name)
    missing = expected - passed - skipped
    if not expected or missing or skipped != allowed_skips or passed & skipped:
        raise ValueError(f'Incomplete Go run, missing {sorted(missing)}, skipped {sorted(skipped)}')
    print('Go race tests', dict(stats))


if __name__ == '__main__':
    root = Path(__file__).resolve().parents[1] / '.work' / 'checks'
    expected = {s for s in (root / 'go.list').read_text().splitlines() if s.startswith('Test')}
    required = BOUNDARY | DAMAGE | {'TestQualityGatewayRoutes', 'TestTrafficB11EscapedBudget'}
    if required - expected:
        raise SystemExit(f'Incomplete test discovery: {sorted(required - expected)}')
    with (root / 'go.jsonl').open() as stream:
        verify(stream, expected, BOUNDARY)
