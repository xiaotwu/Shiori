import type { InstanceStatus } from './api';

export interface SignUpRules {
  /** The instance has no accounts: the form creates the administrator. */
  setup: boolean;
  /** Only invited people may create accounts. */
  inviteOnly: boolean;
  /** This visitor may see the Create Account form. */
  canRegister: boolean;
}

/**
 * Decides what the sign-in page offers. Until the instance status loads, it
 * behaves as before (both modes), and the server still enforces the rules.
 */
export function signUpRules(instance: InstanceStatus | null, invitation: string): SignUpRules {
  const setup = instance?.setupRequired === true;
  const inviteOnly = !setup && instance?.registration === 'invite';
  return { setup, inviteOnly, canRegister: !inviteOnly || invitation !== '' };
}
