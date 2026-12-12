import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

const run = spawnSync('go', ['test', '-run', '^TestBrowser$', '-v', '-count=1', '.'], {
  cwd: fileURLToPath(new URL('../../',import.meta.url)),
  stdio: 'inherit',
  env: {...process.env, MH_BROWSER_TEST:'1'}
})
if (run.error) throw run.error
process.exitCode = run.status ?? 1
