import { describe, expect, it } from 'vitest';
import { signUpRules } from './signUp';

describe('sign-up rules', () => {
  it('offers both modes before the instance status loads', () => {
    expect(signUpRules(null, '')).toEqual({ setup: false, inviteOnly: false, canRegister: true });
  });

  it('turns the form into first-run setup on an empty instance, even in invite mode', () => {
    expect(signUpRules({ setupRequired: true, registration: 'invite' }, '')).toEqual({ setup: true, inviteOnly: false, canRegister: true });
  });

  it('hides account creation without an invitation in invite mode', () => {
    expect(signUpRules({ setupRequired: false, registration: 'invite' }, '').canRegister).toBe(false);
    expect(signUpRules({ setupRequired: false, registration: 'invite' }, 'a'.repeat(43)).canRegister).toBe(true);
    expect(signUpRules({ setupRequired: false, registration: 'open' }, '').canRegister).toBe(true);
  });
});
