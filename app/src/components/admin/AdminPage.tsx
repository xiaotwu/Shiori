import { useCallback, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import {
  ApiError, downloadBackup, getAdminOverview, getInstanceMembers, requestBackup, setInstanceAdmin, setRegistrationMode,
  type AdminOverview, type BackupRecord, type InstanceMember, type RegistrationMode, type User,
} from '../../lib/api';
import { useI18n } from '../../i18n';
import WorkshopIcon from '../workshop/WorkshopIcon';
import './admin.css';

function formatBytes(bytes?: number): string {
  if (bytes === undefined) return '';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
}

export default function AdminPage({ user }: { user: User }) {
  const { messages: { admin: text }, formatDate } = useI18n();
  const [overview, setOverview] = useState<AdminOverview | null>(null);
  const [members, setMembers] = useState<InstanceMember[]>([]);
  const [loadError, setLoadError] = useState('');
  const [notice, setNotice] = useState('');
  const [actionError, setActionError] = useState('');
  const [busy, setBusy] = useState(false);

  const load = useCallback(() => Promise.all([getAdminOverview(), getInstanceMembers()]).then(
    ([nextOverview, nextMembers]) => {
      setOverview(nextOverview);
      setMembers(nextMembers);
      setLoadError('');
    },
    (error: unknown) => {
      setLoadError(error instanceof ApiError && error.status === 403 ? text.forbidden : text.loadError);
    },
  ), [text]);

  useEffect(() => { void load(); }, [load]);

  // Follow a queued or running backup until it settles.
  const pending = overview?.backups.history?.some(backup => backup.status === 'queued' || backup.status === 'running');
  useEffect(() => {
    if (!pending) return;
    const timer = window.setInterval(() => { void load(); }, 5000);
    return () => window.clearInterval(timer);
  }, [pending, load]);

  async function act(action: () => Promise<void>, failure: string, success = '') {
    setBusy(true);
    setActionError('');
    setNotice('');
    try {
      await action();
      setNotice(success);
      await load();
    } catch (error) {
      setActionError(error instanceof ApiError ? error.message : failure);
    } finally {
      setBusy(false);
    }
  }

  const header = (
    <header className="admin-header">
      <Link to="/workplace" className="admin-back"><WorkshopIcon name="back" /> {text.back}</Link>
      <h1>{text.title}</h1>
    </header>
  );

  if (loadError) {
    return <main className="admin-page">{header}
      <p role="alert" className="shell-account-error">{loadError}</p>
      <button type="button" className="shell-pill" onClick={() => void load()}>{text.retry}</button>
    </main>;
  }
  if (!overview) return <main className="admin-page">{header}<p>{text.loading}</p></main>;

  const history: BackupRecord[] = overview.backups.history ?? [];
  const offsite = overview.backups.offsite?.enabled ? overview.backups.offsite : null;
  const adminCount = members.filter(member => member.instanceAdmin).length;
  return (
    <main className="admin-page">
      {header}
      {(notice || actionError) && (
        <p role={actionError ? 'alert' : 'status'} className={actionError ? 'shell-account-error' : 'admin-notice'}>
          {actionError || notice}
        </p>
      )}

      <section className="admin-card" aria-labelledby="admin-health">
        <h2 id="admin-health">{text.health.title}</h2>
        <ul className="admin-checks">
          {overview.checks.map(check => (
            <li key={check.name} data-status={check.status}>
              <span className="admin-dot" aria-hidden="true" />
              <strong>{check.name}</strong>
              <span className="admin-check-status">{text.health[check.status]}</span>
              <p>{check.detail}</p>
            </li>
          ))}
        </ul>
      </section>

      <section className="admin-card" aria-labelledby="admin-registration">
        <h2 id="admin-registration">{text.registration.title}</h2>
        <fieldset className="admin-options" disabled={busy}>
          {(['open', 'invite'] as RegistrationMode[]).map(mode => (
            <label key={mode}>
              <input type="radio" name="registration" value={mode} checked={overview.registration === mode}
                onChange={() => void act(() => setRegistrationMode(mode), text.registration.error, text.registration.saved)} />
              {text.registration[mode]}
            </label>
          ))}
        </fieldset>
        {overview.registration === 'invite' && <p className="admin-hint">{text.registration.inviteHint}</p>}
      </section>

      <section className="admin-card" aria-labelledby="admin-backups">
        <div className="admin-card-title">
          <h2 id="admin-backups">{text.backups.title}</h2>
          {overview.backups.enabled && (
            <button type="button" className="shell-pill shell-pill-primary" disabled={busy || pending}
              onClick={() => void act(async () => { await requestBackup(); }, text.backups.error, text.backups.queued)}>
              {text.backups.now}
            </button>
          )}
        </div>
        {!overview.backups.enabled ? <p className="admin-hint">{text.backups.off}</p> : <>
          <p className="admin-hint">
            {text.backups.schedule(overview.backups.interval, overview.backups.keep)}{' '}
            {offsite ? text.backups.offsiteOn(offsite.bucket ?? '', offsite.keep ?? 0) : text.backups.offsite}
          </p>
          {history.length === 0 ? <p>{text.backups.empty}</p> : (
            <table className="admin-table">
              <thead><tr>
                <th>{text.backups.columns.when}</th><th>{text.backups.columns.how}</th>
                <th>{text.backups.columns.state}</th><th>{text.backups.columns.size}</th>
                {offsite && <th>{text.backups.columns.offsite}</th>}<th />
              </tr></thead>
              <tbody>
                {history.map(backup => (
                  <tr key={backup.id}>
                    <td>{formatDate(backup.createdAt)}</td>
                    <td>{backup.trigger === 'schedule' ? text.backups.scheduled : text.backups.manual}</td>
                    <td data-status={backup.status} title={backup.error || undefined}>{text.backups.status[backup.status]}</td>
                    <td>{formatBytes(backup.sizeBytes)}</td>
                    {offsite && (
                      <td data-status={backup.offsiteStatus === 'uploaded' ? 'succeeded' : backup.offsiteStatus}
                        title={backup.offsiteError || (backup.offsiteAt ? formatDate(backup.offsiteAt) : undefined)}>
                        {backup.offsiteStatus ? text.backups.offsiteStatus[backup.offsiteStatus] : ''}
                      </td>
                    )}
                    <td>{backup.status === 'succeeded' && (
                      <button type="button" className="admin-link" disabled={busy}
                        onClick={() => void act(() => downloadBackup(backup), text.backups.downloadError)}>
                        <WorkshopIcon name="download" /> {text.backups.download}
                      </button>
                    )}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>}
      </section>

      <section className="admin-card" aria-labelledby="admin-people">
        <h2 id="admin-people">{text.people.title}</h2>
        <ul className="admin-people">
          {members.map(member => (
            <li key={member.id}>
              <div>
                <strong>{member.displayName}{member.id === user.id ? ` (${text.people.you})` : ''}</strong>
                <span>{member.email}</span>
              </div>
              <span className="admin-role">{member.instanceAdmin ? text.people.admin : text.people.member}</span>
              <button type="button" className="shell-pill" disabled={busy || (member.instanceAdmin && adminCount === 1)}
                title={member.instanceAdmin && adminCount === 1 ? text.people.lastAdmin : undefined}
                onClick={() => void act(() => setInstanceAdmin(member.id, !member.instanceAdmin), text.people.error)}>
                {member.instanceAdmin ? text.people.removeAdmin : text.people.makeAdmin}
              </button>
            </li>
          ))}
        </ul>
      </section>
    </main>
  );
}
