"""Read-only capacity preflight for the Sub2API conversation pilot. Run on the Docker host."""

import argparse
import json
import os
import stat
import subprocess
import time
from pathlib import Path


def command(*args, timeout=15):
    return subprocess.run(
        args, check=True, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        text=True, timeout=timeout,
    ).stdout.strip()


def mounted_path(container, destination):
    # Never inspect or log the container environment as a whole.
    mounts = json.loads(command('docker', 'inspect', '--format', '{{json .Mounts}}', container))
    for mount in mounts:
        if mount['Destination'] == destination and mount['Type'] in ('bind', 'volume'):
            return Path(mount['Source']).resolve(strict=True)
    raise ValueError('expected mount missing')


PAUSE_MARKER = '.conversation-history-disk-paused'


def read_pause_marker(app):
    try:
        info = (app / PAUSE_MARKER).lstat()
    except FileNotFoundError:
        return False
    if not stat.S_ISREG(info.st_mode) or info.st_size != 0:
        raise ValueError('unexpected guard marker')
    return True


def capacity(info, previously_paused=False):
    # Same calculation as gopsutil's Unix disk.Usage. Reserved blocks are
    # unavailable to the application, even when the disk is measured as root.
    used = (info.f_blocks - info.f_bfree) * info.f_frsize
    available = info.f_bavail * info.f_frsize
    total = info.f_blocks * info.f_frsize
    effective = used + available
    if effective <= 0 or effective > total or used < 0 or available < 0:
        raise ValueError('disk statistics unavailable')
    # Never make threshold decisions on the display percentage.
    def at(percent):
        return 100 * used >= percent * effective

    action = 'pause' if at(80) else 'hold' if at(78) else 'resume_allowed'
    return {
        'total_bytes': total, 'used_bytes': used, 'available_bytes': available,
        'host_used_percent': round(100 * used / total, 3),
        'history_used_percent': round(100 * used / effective, 3),
        'history_action': action,
        'pause': at(80) or (previously_paused and at(78)),
        'warning': at(70), 'prepare': at(80), 'critical': at(85), 'urgent': at(90),
        'minimum_bytes_to_below_78': max(0, used - (78 * effective - 1) // 100),
        'minimum_bytes_to_below_80': max(0, used - (80 * effective - 1) // 100),
        'minimum_bytes_to_below_70': max(0, used - (70 * effective - 1) // 100),
        'free_inodes': info.f_favail,
    }


def inspect_host(sizes=False):
    app = mounted_path('sub2api', '/app/data')
    pg = mounted_path('sub2api-postgres', '/var/lib/postgresql/18/docker')
    # Query only the disk path override, not secrets or the complete config.
    target = command('docker', 'exec', 'sub2api', 'sh', '-c',
                     'printf "%s" "${CONVERSATION_DISK_PATH:-/app/data}"')
    mounts = {'root': Path('/'), 'app_data': app, 'database': pg}
    previous = read_pause_marker(app)
    result = {name: capacity(os.statvfs(p), previous) for name, p in mounts.items()}
    result['pause_marker'] = previous
    result['uses_checked_path'] = target == '/app/data'
    result['same_device'] = app.stat().st_dev == pg.stat().st_dev
    result['capacity_check_only'] = (
        result['uses_checked_path'] and result['same_device'] and
        not any(result[name]['pause'] for name in mounts)
    )
    marker = Path('/var/lib/sub2api-backup/last-success')
    result['restic_marker_age_seconds'] = int(time.time() - marker.stat().st_mtime) if marker.is_file() else None
    if sizes:
        result['sizes_bytes'] = {}
        for name, p in {'app_data': app, 'database': pg,
                        'release_backups': Path('/opt/sub2api/backups'),
                        'system_backups': marker.parent, 'logs': Path('/var/log')}.items():
            if p.is_dir():
                result['sizes_bytes'][name] = int(command('ionice', '-c3', 'du', '-sx',
                    '-B1', '--', str(p), timeout=90).split()[0])
        result['docker'] = command('docker', 'system', 'df', '--format',
                                   '{{.Type}} {{.Size}} {{.Reclaimable}}', timeout=60).splitlines()
    return result


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--sizes', action='store_true', help='include low-priority size checks')
    try:
        report = inspect_host(parser.parse_args().sizes)
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError):
        raise SystemExit('Capacity unknown. Verify mounts and Docker access before enabling history.') from None
    print(json.dumps(report, indent=2))
    raise SystemExit(0 if report['capacity_check_only'] else 2)
