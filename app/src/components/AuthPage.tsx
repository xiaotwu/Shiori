import { useEffect, useId, useState } from 'react';
import { Link } from 'react-router-dom';
import { useAuth } from './AuthContext';
import { getInstance, type InstanceStatus } from '../lib/api';
import { readBoardCredential } from '../lib/boardSharing';
import { signUpRules } from '../lib/signUp';
import { useI18n } from '../i18n';
import ShioriMark from './ShioriMark';

interface AuthPageProps {
  onSuccess?: () => void;
  initialMode?: 'login' | 'register';
  variant?: 'page' | 'modal';
}

export default function AuthPage({ onSuccess, initialMode = 'login', variant = 'page' }: AuthPageProps) {
  const { login, register } = useAuth();
  const { messages: { workshop: { auth: text } } } = useI18n();
  const [mode, setMode] = useState<'login' | 'register'>(initialMode);
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [instance, setInstance] = useState<InstanceStatus | null>(null);
  const id = useId();
  // An invitation link carries its token in the fragment through sign-in.
  const credential = readBoardCredential(window.location.hash);
  const invitation = credential?.kind === 'invite' ? credential.token : '';

  useEffect(() => {
    let current = true;
    getInstance().then(status => { if (current) setInstance(status); }).catch(() => undefined);
    return () => { current = false; };
  }, []);

  const { setup, inviteOnly, canRegister } = signUpRules(instance, invitation);
  const effectiveMode = setup ? 'register' : canRegister ? mode : 'login';

  const [shownMode, setShownMode] = useState(initialMode);
  if (shownMode !== initialMode) {
    setShownMode(initialMode);
    setMode(initialMode);
    setError(null);
  }

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    setError(null);
    setLoading(true);
    try {
      if (effectiveMode === 'login') await login(email, password);
      else await register(email, password, displayName, invitation);
      onSuccess?.();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : text.error);
    } finally {
      setLoading(false);
    }
  };

  const form = (
    <div className="shell-auth-form">
      <div className="shell-auth-brand">
        {variant === 'page' ? (
          <Link to="/" aria-label={text.home}><ShioriMark size={34} /></Link>
        ) : <ShioriMark size={34} />}
        <strong>Shiori</strong>
      </div>
      {setup ? (
        <div className="shell-auth-setup">
          <h1>{text.setupTitle}</h1>
          <p>{text.setupIntro}</p>
        </div>
      ) : canRegister ? (
        <div className="shell-auth-modes" role="group" aria-label={mode === 'login' ? text.signIn : text.createAccount}>
          <button type="button" aria-pressed={mode === 'login'} onClick={() => setMode('login')}>{text.signIn}</button>
          <button type="button" aria-pressed={mode === 'register'} onClick={() => setMode('register')}>{text.createAccount}</button>
        </div>
      ) : null}
      {inviteOnly && !invitation && <p className="shell-auth-note">{text.inviteOnly}</p>}
      {inviteOnly && invitation && effectiveMode === 'register' && <p className="shell-auth-note">{text.invited}</p>}

      {error && <p role="alert" className="shell-account-error">{error}</p>}
      <form onSubmit={handleSubmit}>
        {effectiveMode === 'register' && (
          <label htmlFor={`${id}-name`}>
            {text.displayName}
            <input
              id={`${id}-name`}
              type="text"
              value={displayName}
              onChange={event => setDisplayName(event.target.value)}
              autoComplete="name"
              placeholder={text.displayNamePlaceholder}
              required
            />
          </label>
        )}
        <label htmlFor={`${id}-email`}>
          {text.email}
          <input
            id={`${id}-email`}
            type="email"
            value={email}
            onChange={event => setEmail(event.target.value)}
            autoComplete="email"
            placeholder="you@example.com"
            required
          />
        </label>
        <label htmlFor={`${id}-password`}>
          {text.password}
          <input
            id={`${id}-password`}
            type="password"
            value={password}
            onChange={event => setPassword(event.target.value)}
            autoComplete={effectiveMode === 'register' ? 'new-password' : 'current-password'}
            minLength={6}
            required
          />
        </label>
        <button type="submit" disabled={loading} className="shell-pill shell-pill-primary">
          {loading ? text.processing : setup ? text.setupAction : effectiveMode === 'login' ? text.signIn : text.createAccount}
        </button>
      </form>
    </div>
  );

  return variant === 'modal' ? form : <div className="shell-auth-page"><div className="shell-popover">{form}</div></div>;
}
