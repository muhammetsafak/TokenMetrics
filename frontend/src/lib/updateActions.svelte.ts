// The call pattern shared by the update banner and the update settings: one
// call at a time, its failure shown as text, and a restart that stays locked.
import { errorMessage } from './api'

export type UpdateAction = 'check' | 'install' | 'skip' | 'restart' | 'open'

export function createUpdateRunner() {
  let busy = $state<UpdateAction | ''>('') // the action whose call is in flight
  let error = $state('')

  return {
    get busy() {
      return busy
    },
    get error() {
      return error
    },
    clearError() {
      error = ''
    },
    /**
     * Runs the call; resolves true when it succeeded. A second call while one
     * is in flight is dropped (also a click that lands before the disabled
     * state renders). The restart quits the application, so it stays busy and
     * the button cannot be pressed twice; every other action frees up again.
     */
    async run(name: UpdateAction, fn: () => Promise<unknown>): Promise<boolean> {
      if (busy !== '') return false
      busy = name
      error = ''
      try {
        await fn()
      } catch (e) {
        error = errorMessage(e)
        busy = ''
        return false
      }
      if (name !== 'restart') busy = ''
      return true
    },
  }
}
