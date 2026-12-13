/**
 * M2 lease harness: hold or try the SHIPPED DSH cross-process write lease over
 * a session directory.
 *
 *   node dsh-lease.mjs hold --dir <sessionDir>
 *       Acquire the lease, print `ACQUIRED` + `HOLDING`, hold until stdin
 *       closes (EOF), then release and print `RELEASED`. Exit 4 when another
 *       process already owns the lease.
 *
 *   node dsh-lease.mjs try --dir <sessionDir>
 *       Acquire if free (print `ACQUIRED`, release, exit 0) or report
 *       `OWNED` when another process holds it (exit 0).
 *
 * On Windows this is the same named kernel semaphore
 * `Local\dsh-session-lock-<sha256(lowercase(absolute session.lock path))>` the
 * live harness uses; on POSIX it is the same non-blocking flock(2) with the
 * inode re-check. Running this script against a directory a `lin` writer holds
 * (or vice versa) is therefore a genuine cross-implementation contention test.
 */

import { once } from 'node:events'
import { assertCopyPath, loadLease, parseArguments, report } from './dsh-shared.mjs'

async function hold(dir) {
  assertCopyPath(dir)
  const SessionWriteLease = await loadLease()
  let lease
  try {
    lease = await SessionWriteLease.acquire(dir, 'm2-lease-holder')
  } catch (error) {
    if (error?.name === 'SessionAlreadyOwnedError') {
      process.stdout.write('OWNED\n')
      process.exitCode = 4
      return
    }
    throw error
  }
  process.stdout.write('ACQUIRED\nHOLDING\n')
  await new Promise((resolve) => {
    // Hold until the parent closes our stdin; a killed process releases the
    // kernel object as well, which is the crash-takeover path.
    process.stdin.on('end', resolve)
    process.stdin.on('close', resolve)
    process.stdin.resume()
  })
  await lease.release()
  process.stdout.write('RELEASED\n')
}

async function tryAcquire(dir) {
  assertCopyPath(dir)
  const SessionWriteLease = await loadLease()
  try {
    const lease = await SessionWriteLease.acquire(dir, 'm2-lease-probe')
    await lease.release()
    process.stdout.write('ACQUIRED\n')
    report({ ok: true, command: 'lease-try', dir, lease: 'acquired-and-released' })
  } catch (error) {
    if (error?.name === 'SessionAlreadyOwnedError') {
      process.stdout.write('OWNED\n')
      report({ ok: true, command: 'lease-try', dir, lease: 'owned-by-another-writer' })
      return
    }
    throw error
  }
}

async function main(argv) {
  const command = argv[0]
  const options = parseArguments(argv.slice(1), { values: ['dir'] })
  if (options.dir === undefined) throw new Error(`${command} requires --dir`)
  if (command === 'hold') return hold(options.dir)
  if (command === 'try') return tryAcquire(options.dir)
  throw new Error(`unknown command "${command}" (expected hold|try)`)
}

try {
  await main(process.argv.slice(2))
} catch (error) {
  const message = `${error?.name ?? 'Error'}: ${error?.message ?? String(error)}`
  process.stderr.write(`LEASE_FAILED ${message}\n`)
  process.stdout.write(`RESULT=FAILED\n`)
  process.exitCode = 3
}
