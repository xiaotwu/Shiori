import { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { updateRoom, type User } from '../lib/api';
import {
  createOrganization, createProject, createProjectBoard, createProjectDoc, createProjectPresentation, createProjectSheet, createWorkspace, getDirectory,
  moveBoard, resourceNames, resourcePath, setBoardArchive, setBoardFavorite,
  type Directory, type DirectoryBoard, type Organization, type Project, type ResourceKind, type Workspace,
} from '../lib/directory';
import { useTheme } from '../lib/useTheme';
import { useAppearance } from '../lib/useAppearance';
import { meetingPath, useWorkshopResource, workshopPath, type Inbox } from '../lib/workshop';
import { useI18n } from '../i18n';
import ShioriMark from './ShioriMark';
import AccountPopover from './workshop/AccountPopover';
import BoardCollection, { type BoardAction, type BoardEntry, type BoardLayout } from './workshop/BoardCollection';
import BoardFilesPanel from './BoardFilesPanel';
import ProjectImportDialog from './workshop/ProjectImportDialog';
import ProjectFilesActions from './workshop/ProjectFilesActions';
import { ImportProjectDialog, ProjectBranchDialog } from './workshop/ProjectBranchDialogs';
import { ExportProjectArchiveDialog, RestoreProjectArchiveDialog } from './workshop/ProjectArchiveDialogs';
import MeetingEditor from './workshop/MeetingEditor';
import WorkshopDialog, { type DialogField, type DialogSelection } from './workshop/WorkshopDialog';
import { ProjectAccess, ProjectList, TeamMembers } from './workshop/TeamDirectoryPanels';
import { WorkshopRecents, WorkshopSearch } from './workshop/DiscoveryPanels';
import TeamRelationships from './workshop/TeamRelationships';
import { WorkshopCalendar } from './workshop/WorkshopCalendar';
import WorkshopInbox from './workshop/WorkshopInbox';
import WorkshopNavigation, { type WorkshopView } from './workshop/WorkshopNavigation';
import WorkshopIcon, { type WorkshopIconName } from './workshop/WorkshopIcon';
import './workshop/workshop.css';
import './workshop/workshop-panels.css';

interface WorkspaceDashboardProps {
  user: User;
  onLogout: () => void | Promise<void>;
}

type CollectionView = 'recent' | 'favorites' | 'shared' | 'archive';
type Sort = 'updated' | 'name';

const collectionIcons: Record<CollectionView, WorkshopIconName> = {
  recent: 'board', favorites: 'star', shared: 'shared', archive: 'archive',
};

interface DirectoryLoad {
  key: string;
  directory?: Directory;
  error?: string;
}

interface ModalSettings {
  title: string;
  submitLabel: string;
  field?: DialogField;
  selection?: DialogSelection;
  save: (name: string, selectionId: string) => Promise<void>;
}

interface ActiveModal extends ModalSettings {
  returnFocus: HTMLElement | null;
}

interface ProjectLocation {
  project: Project;
  workspace: Workspace;
  organization: Organization;
}

const noProjects: Project[] = [];

function errorMessage(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

function organizationPreferenceKey(userId: string): string {
  return `shiori-workshop-organization:${userId}`;
}

function legacyOrganizationPreferenceKey(userId: string): string {
  return `openjam-workbench-organization-v1:${userId}`;
}

function earlierOrganizationPreferenceKey(userId: string): string {
  return `shiori-workbench-organization-v1:${userId}`;
}

function getOrganizationPreference(userId: string): string | null {
  try {
    return sessionStorage.getItem(earlierOrganizationPreferenceKey(userId))
      ?? sessionStorage.getItem(legacyOrganizationPreferenceKey(userId))
      ?? sessionStorage.getItem(organizationPreferenceKey(userId));
  } catch {
    return null;
  }
}

interface BoardEntryOptions {
  directory: Directory | undefined;
  locations: Map<string, ProjectLocation>;
  activeProject: Project | undefined;
  collectionView: CollectionView;
  organizationId: string | undefined;
  organizationKind: Organization['kind'] | undefined;
  userId: string;
  sort: Sort;
  collator: Intl.Collator;
  personalDrafts: string;
  sharedBoard: string;
}

// The files the current view lists. A hook, so the React Compiler can see
// that its inputs are not changed after the list is computed.
function useBoardEntries({
  directory, locations, activeProject, collectionView, organizationId, organizationKind,
  userId, sort, collator, personalDrafts, sharedBoard,
}: BoardEntryOptions): BoardEntry[] {
  return useMemo(() => {
    const projectCounts = new Map<string, number>();
    for (const { organization: owner, project } of locations.values()) {
      if (project.role === 'manager') projectCounts.set(owner.id, (projectCounts.get(owner.id) ?? 0) + 1);
    }

    const visible: BoardEntry[] = [];
    for (const board of [...(directory?.boards ?? []), ...(directory?.docs ?? []), ...(directory?.sheets ?? []), ...(directory?.slides ?? [])]) {
      const location = board.projectId ? locations.get(board.projectId) : undefined;
      const ownOrganization = location !== undefined && location.organization.id === organizationId;
      const legacyPersonalBoard = !location && board.ownerId === userId && organizationKind === 'personal';
      const archived = board.archivedAt !== null && (board.permission === 'owner' || location?.organization.kind === 'team');
      const boardLocation = location ? `${location.workspace.name} / ${location.project.name}` : sharedBoard;

      if (activeProject) {
        if (archived !== (collectionView === 'archive') || board.projectId !== activeProject.id) continue;
      } else if (collectionView === 'archive') {
        if (!archived || (!ownOrganization && !legacyPersonalBoard)) continue;
      } else {
        if (archived) continue;
        if (collectionView === 'favorites' && !board.favorite) continue;
        if (collectionView === 'shared' && (board.permission === 'owner' || location)) continue;
        if (collectionView === 'recent' && !ownOrganization && !legacyPersonalBoard) continue;
      }

      visible.push({
        board,
        location: location
          ? (ownOrganization ? boardLocation : `${location.organization.name} / ${location.project.name}`)
          : (legacyPersonalBoard ? personalDrafts : boardLocation),
        canMove: board.permission === 'owner' && location !== undefined
          && (projectCounts.get(location.organization.id) ?? 0) > 1,
      });
    }

    return visible.sort((a, b) => sort === 'name'
      ? collator.compare(a.board.name, b.board.name)
      : Date.parse(b.board.updatedAt) - Date.parse(a.board.updatedAt));
  }, [activeProject, collator, collectionView, directory, locations, organizationId, organizationKind, personalDrafts, sharedBoard, sort, userId]);
}

export default function WorkspaceDashboard({ user, onLogout }: WorkspaceDashboardProps) {
  const navigate = useNavigate();
  const location = useLocation();
  const [params, setParams] = useSearchParams();
  const [attempt, setAttempt] = useState(0);
  const [load, setLoad] = useState<DirectoryLoad | null>(null);
  const [query, setQuery] = useState('');
  const [sort, setSort] = useState<Sort>('updated');
  const [layout, setLayout] = useState<BoardLayout>('grid');
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [showImport, setShowImport] = useState(false);
  const [importTarget, setImportTarget] = useState<{ kind: 'doc' | 'sheet' | 'slides'; project: Project }>();
  const [meetingScope, setMeetingScope] = useState<{ value: string; label: string }>();
  const [projectDialog, setProjectDialog] = useState<{ id: string; mode: 'import' | 'sync' }>();
  const [archiveDialog, setArchiveDialog] = useState<{ scope: string; mode: 'export' | 'restore' }>();
  const [menuId, setMenuId] = useState<string | null>(null);
  const [modal, setModal] = useState<ActiveModal | null>(null);
  const [dialogBusy, setDialogBusy] = useState(false);
  const [dialogError, setDialogError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [notice, setNotice] = useState('');
  const [busyBoards, setBusyBoards] = useState<ReadonlySet<string>>(() => new Set());
  const mobileMenuButton = useRef<HTMLButtonElement>(null);
  const mobileCloseButton = useRef<HTMLButtonElement>(null);
  const { theme, setTheme, isDark } = useTheme();
  const { appearance } = useAppearance(user.id);
  const inbox = useWorkshopResource<Inbox>(workshopPath + '/inbox', 8_000);
  const { locale, formatNumber, messages: { workshop: { directory: text, teams: teamText } } } = useI18n();
  const collator = useMemo(() => new Intl.Collator(locale, { numeric: true, sensitivity: 'base' }), [locale]);

  const key = `${user.id}:${attempt}`;
  const currentLoad = load?.key === key ? load : null;
  const directory = currentLoad?.directory;
  const loadError = currentLoad?.error;
  const loading = currentLoad === null;

  useEffect(() => {
    const controller = new AbortController();
    let pending = false;
    function refreshDirectory() {
      if (pending || document.visibilityState === 'hidden') return;
      pending = true;
      void getDirectory(controller.signal)
        .then((data) => {
          if (!controller.signal.aborted) setLoad({ key, directory: data });
        })
        .catch((error: unknown) => {
          if (!controller.signal.aborted) setLoad({ key, error: errorMessage(error, text.loadBoardsError) });
        })
        .finally(() => { pending = false; });
    }
    refreshDirectory();
    window.addEventListener('focus', refreshDirectory);
    document.addEventListener('visibilitychange', refreshDirectory);
    const timer = window.setInterval(refreshDirectory, 20_000);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      window.removeEventListener('focus', refreshDirectory);
      document.removeEventListener('visibilitychange', refreshDirectory);
    };
  }, [key, text.loadBoardsError]);

  useEffect(() => {
    if (!menuId) return;
    const closeOutside = (event: PointerEvent) => {
      if (event.target instanceof Element && !event.target.closest('[data-workshop-board-menu]')) setMenuId(null);
    };
    document.addEventListener('pointerdown', closeOutside);
    return () => document.removeEventListener('pointerdown', closeOutside);
  }, [menuId]);

  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(''), 5500);
    return () => window.clearTimeout(timer);
  }, [notice]);

  useEffect(() => {
    if (mobileNavOpen) mobileCloseButton.current?.focus();
  }, [mobileNavOpen]);

  const preferredOrganization = getOrganizationPreference(user.id);
  const organizationId = params.get('organization');
  const personal = directory?.organizations.find(item => item.kind === 'personal');
  const teams = directory?.organizations.filter(item => item.kind === 'team') ?? [];
  const requestedTeam = teams.find(item => item.id === organizationId);
  const section = params.get('section');
  const teamMode = section === 'teams' || (section !== 'projects' && requestedTeam !== undefined);
  const organization = teamMode
    ? organizationId ? requestedTeam : teams.find(item => item.id === preferredOrganization) ?? teams[0]
    : personal;
  const canAddWorkspace = organization?.role === 'owner' || organization?.role === 'admin';
  const activeOrganizationId = organization?.id;
  const projectId = params.get('project');
  const requestedView = params.get('view');
  const view: WorkshopView = requestedView === 'inbox' || requestedView === 'calendar' || requestedView === 'recents'
    || requestedView === 'favorites' || requestedView === 'shared' || requestedView === 'archive' ? requestedView
    : section || organizationId || projectId || requestedView === 'recent' ? 'recent' : 'inbox';
  const collectionView: CollectionView = view === 'favorites' || view === 'shared' || view === 'archive' ? view : 'recent';
  const workshopHome = view === 'inbox' || view === 'calendar' || view === 'recents';

  useEffect(() => {
    if (!activeOrganizationId || !teamMode || view !== 'recent') return;
    try {
      sessionStorage.setItem(organizationPreferenceKey(user.id), activeOrganizationId);
      // A rolled-back client can update the same tab before the next upgrade.
      sessionStorage.setItem(legacyOrganizationPreferenceKey(user.id), activeOrganizationId);
      sessionStorage.removeItem(earlierOrganizationPreferenceKey(user.id));
    } catch {
      // Navigation still works when browser storage is unavailable.
    }
  }, [activeOrganizationId, teamMode, user.id, view]);

  const locations = useMemo(() => {
    const workspaces = new Map(directory?.workspaces.map((item) => [item.id, item]));
    const organizations = new Map(directory?.organizations.map((item) => [item.id, item]));
    const projects = new Map<string, ProjectLocation>();
    for (const project of directory?.projects ?? noProjects) {
      const workspace = workspaces.get(project.workspaceId);
      const owner = workspace && organizations.get(workspace.organizationId);
      if (workspace && owner) projects.set(project.id, { project, workspace, organization: owner });
    }
    return projects;
  }, [directory?.organizations, directory?.projects, directory?.workspaces]);

  const organizationWorkspaces = directory?.workspaces.filter((item) => item.organizationId === organization?.id) ?? [];
  const selectedLocation = projectId ? locations.get(projectId) : undefined;
  const activeProject = selectedLocation?.organization.id === organization?.id ? selectedLocation?.project : undefined;
  const organizationProjects = directory?.projects.filter((item) => locations.get(item.id)?.organization.id === organization?.id) ?? noProjects;
  const editableProjects = organizationProjects.filter(item => item.role === 'manager' || item.role === 'edit');
  const defaultProject = activeProject
    ? editableProjects.find(item => item.id === activeProject.id)
    : editableProjects.find(item => item.isDefault) ?? editableProjects[0];
  const search = query.trim();
  const showAreaHome = !activeProject && view === 'recent' && !search;
  const showBoardTools = !workshopHome && !search;
  const projectsByTeam = useMemo(() => {
    const byTeam = new Map<string, Project[]>();
    for (const { organization: owner, project } of locations.values()) {
      if (owner.kind === 'team') byTeam.set(owner.id, [...byTeam.get(owner.id) ?? [], project]);
    }
    return byTeam;
  }, [locations]);
  const personalProjects = (directory?.projects ?? noProjects)
    .filter(project => locations.get(project.id)?.organization.id === personal?.id);

  const entries = useBoardEntries({
    directory, locations, activeProject, collectionView, organizationId: activeOrganizationId,
    organizationKind: organization?.kind, userId: user.id, sort, collator,
    personalDrafts: text.personalDrafts, sharedBoard: text.sharedBoard,
  });

  function closeMobileNav() {
    setMobileNavOpen(false);
    mobileMenuButton.current?.focus();
  }

  function changeDestination(next: URLSearchParams) {
    setParams(next);
    setQuery('');
    setMenuId(null);
    setActionError(null);
    if (mobileNavOpen) closeMobileNav();
  }

  function selectDestination(destinationOrganization: string, destinationProject?: string) {
    const next = new URLSearchParams({ section: teams.some(team => team.id === destinationOrganization) ? 'teams' : 'projects' });
    if (destinationOrganization) next.set('organization', destinationOrganization);
    if (destinationProject) next.set('project', destinationProject);
    changeDestination(next);
  }

  function selectView(destination: WorkshopView) {
    const next = new URLSearchParams({ view: destination });
    if (destination === 'archive' && teamMode && activeOrganizationId) {
      next.set('section', 'teams');
      next.set('organization', activeOrganizationId);
    }
    changeDestination(next);
  }

  function selectProject(id: string) {
    const location = locations.get(id);
    if (location) selectDestination(location.organization.id, id);
  }

  function selectConversation(id?: string) {
    const next = new URLSearchParams({ view: 'inbox' });
    if (id) next.set('conversation', id);
    setParams(next);
  }

  function updateDirectory(update: (data: Directory) => Directory) {
    setLoad((previous) => previous?.key === key && previous.directory
      ? { key, directory: update(previous.directory) }
      : previous);
  }

  function patchBoard(id: string, changes: Partial<DirectoryBoard>) {
    updateDirectory((data) => ({
      ...data,
      boards: data.boards.map((board) => board.id === id ? { ...board, ...changes } : board),
      docs: (data.docs ?? []).map(doc => doc.id === id ? { ...doc, ...changes } : doc),
      sheets: (data.sheets ?? []).map(sheet => sheet.id === id ? { ...sheet, ...changes } : sheet),
      slides: (data.slides ?? []).map(slide => slide.id === id ? { ...slide, ...changes } : slide),
    }));
  }

  function openModal(settings: ModalSettings) {
    const focused = document.activeElement;
    const trigger = focused?.closest('[data-workshop-board-menu]')?.querySelector<HTMLElement>('[data-workshop-menu-trigger]');
    setMenuId(null);
    setDialogError(null);
    setModal({ ...settings, returnFocus: trigger ?? (focused instanceof HTMLElement ? focused : null) });
  }

  async function submitModal(name: string, selectionId: string) {
    if (!modal || dialogBusy) return;
    setDialogBusy(true);
    setDialogError(null);
    try {
      await modal.save(name, selectionId);
      setModal(null);
    } catch (error) {
      setDialogError(errorMessage(error, text.saveError));
    } finally {
      setDialogBusy(false);
    }
  }

  function addOrganization() {
    openModal({
      title: teamText.newTeam,
      submitLabel: teamText.createTeam,
      field: { label: teamText.teamName, placeholder: text.teamExample },
      save: async (name) => {
        const result = await createOrganization(name);
        changeDestination(new URLSearchParams({ section: 'teams', organization: result.id }));
        setAttempt((current) => current + 1);
      },
    });
  }

  function addWorkspace() {
    if (!organization) return;
    openModal({
      title: text.newWorkspace,
      submitLabel: text.createWorkspace,
      field: { label: text.workspaceName, placeholder: text.workspaceExample },
      save: async (name) => {
        const result = await createWorkspace(organization.id, name);
        updateDirectory((data) => ({ ...data, workspaces: [...data.workspaces, result] }));
      },
    });
  }

  function addProject(workspace: Workspace) {
    openModal({
      title: text.newProject,
      submitLabel: text.createProject,
      field: { label: text.projectName, placeholder: text.projectExample },
      selection: organizationWorkspaces.length > 1 ? {
        label: 'Workspace',
        value: workspace.id,
        options: organizationWorkspaces.map(item => ({ id: item.id, label: item.name })),
      } : undefined,
      save: async (name, workspaceId) => {
        const result = await createProject(workspaceId || workspace.id, name);
        selectDestination(workspace.organizationId, result.id);
        setAttempt(current => current + 1);
      },
    });
  }

  function openResource(kind: ResourceKind, id: string, warnings?: string[]) {
    navigate(resourcePath(kind, id), { state: { workshop: location.pathname + location.search, warnings } });
  }

  function addResource(kind: ResourceKind) {
    if (!defaultProject) return;
    const noun = resourceNames[kind];
    const board = kind === 'board';
    openModal({
      title: board ? text.newBoard : 'New ' + noun,
      submitLabel: board ? text.createBoard : 'Create ' + noun,
      field: { label: board ? text.boardName : noun + ' Name', value: board ? text.untitled : 'Untitled ' + noun },
      selection: activeProject ? undefined : {
        label: text.project,
        value: defaultProject.id,
        options: editableProjects.map((item) => ({
          id: item.id,
          label: `${locations.get(item.id)?.workspace.name} / ${item.name}`,
        })),
      },
      save: async (name, selectionId) => {
        const create = { board: createProjectBoard, doc: createProjectDoc, sheet: createProjectSheet, slides: createProjectPresentation }[kind];
        const file = await create(selectionId || defaultProject.id, name);
        openResource(kind, file.id);
      },
    });
  }

  function handleBoardAction(action: BoardAction, board: DirectoryBoard) {
    if (action === 'reference') {
      setMenuId(null);
      setActionError(null);
      const reference = resourcePath(board.kind, board.id);
      if (!navigator.clipboard) {
        setActionError('Select and copy ' + reference);
        return;
      }
      void navigator.clipboard.writeText(reference)
        .then(() => setNotice('Reference copied.'), () => setActionError('Select and copy ' + reference));
      return;
    }

    if (action === 'rename') {
      openModal({
        title: board.kind === 'board' ? text.renameBoard : 'Rename ' + resourceNames[board.kind],
        submitLabel: text.saveName,
        field: { label: board.kind === 'board' ? text.boardName : resourceNames[board.kind] + ' Name', value: board.name, maxLength: 255 },
        save: async (name) => {
          if (name === board.name) return;
          const result = await updateRoom(board.id, name);
          patchBoard(board.id, { name: result.name, updatedAt: result.updatedAt });
        },
      });
      return;
    }

    if (action === 'move') {
      const origin = board.projectId ? locations.get(board.projectId) : undefined;
      if (!origin) return;
      const options = Array.from(locations.values())
        .filter((item) => item.organization.id === origin.organization.id && item.project.id !== board.projectId && item.project.role === 'manager')
        .map((item) => ({ id: item.project.id, label: `${item.workspace.name} / ${item.project.name}` }));
      if (options.length === 0) return;
      openModal({
        title: text.moveNamedBoard(board.name),
        submitLabel: text.moveBoard,
        selection: { label: text.destinationProject, options },
        save: async (_name, selectionId) => {
          const result = await moveBoard(board.id, selectionId);
          patchBoard(board.id, { projectId: result.projectId });
          setNotice(text.moved(board.name));
        },
      });
      return;
    }

    if (busyBoards.has(board.id)) return;
    setMenuId(null);
    setActionError(null);
    setBusyBoards((previous) => new Set([...previous, board.id]));
    void (async () => {
      try {
        if (action === 'favorite') {
          const result = await setBoardFavorite(board.id, !board.favorite);
          patchBoard(board.id, { favorite: result.favorite });
        } else {
          const result = await setBoardArchive(board.id, board.archivedAt === null);
          patchBoard(board.id, { archivedAt: result.archivedAt });
          setNotice(result.archivedAt ? text.archived(board.name) : text.restored(board.name));
        }
      } catch (error) {
        setActionError(errorMessage(error, text.updateError));
      } finally {
        setBusyBoards((previous) => {
          const next = new Set(previous);
          next.delete(board.id);
          return next;
        });
      }
    })();
  }

  const title = search ? text.searchResults
    : view === 'inbox' ? 'Inbox'
      : view === 'calendar' ? 'Calendar'
        : view === 'recents' ? 'Recents'
          : activeProject?.name ?? (showAreaHome ? (teamMode ? organization?.name ?? (organizationId ? 'Team Unavailable' : teamText.noTeams) : teamText.personal) : text[collectionView]);
  const empty = text.empty[activeProject ? 'recent' : collectionView];
  const firstWorkspace = organizationWorkspaces.find(item => item.isDefault) ?? organizationWorkspaces[0];
  // Plain data for rendering; runPrimaryAction does the work on click.
  const primaryAction = activeProject ? null
    : firstWorkspace ? { label: text.newProject, kind: 'project' as const }
      : organization && canAddWorkspace ? { label: text.newWorkspace, kind: 'workspace' as const }
        : teamMode && !organization ? { label: teamText.newTeam, kind: 'team' as const } : null;
  function runPrimaryAction() {
    if (primaryAction?.kind === 'project' && firstWorkspace) addProject(firstWorkspace);
    else if (primaryAction?.kind === 'workspace') addWorkspace();
    else if (primaryAction?.kind === 'team') addOrganization();
  }
  const scope = !showBoardTools ? undefined : view === 'shared' || view === 'favorites' ? text.allOrganizations
    : selectedLocation && activeProject ? selectedLocation.organization.name
      : view === 'archive' ? organization?.name : undefined;
  const scheduleScope = activeProject ? 'project:' + activeProject.id
    : teamMode && activeOrganizationId ? 'team:' + activeOrganizationId : undefined;
  const canCreateMeeting = activeProject ? Boolean(defaultProject) : organization?.kind === 'team';
  const teamWorkspaces = teams.flatMap(team => (directory?.workspaces ?? [])
    .filter(workspace => workspace.organizationId === team.id).map(workspace => ({
      id: workspace.id, label: team.name + ' / ' + workspace.name,
    })));
  const dialogProject = projectDialog?.id === activeProject?.id ? defaultProject : undefined;
  const showTeamWorkspaceAction = showAreaHome && teamMode && canAddWorkspace && firstWorkspace;
  const calendarDate = params.get('date') ?? undefined;
  const calendarItem = params.get('item') ?? undefined;
  const calendarScope = params.get('scope') ?? undefined;

  return (
    <main className="shiori-workshop">
      <aside
        className="workshop-sidebar"
        id="workshop-sidebar"
        data-open={mobileNavOpen}
        aria-label={text.sidebar}
        onKeyDown={(event) => {
          if (mobileNavOpen && event.key === 'Escape') closeMobileNav();
        }}
      >
        <div className="workshop-sidebar-top">
          <Link
            to="/workplace"
            className="workshop-brand"
            onClick={() => { setQuery(''); setMobileNavOpen(false); }}
          >
            <ShioriMark size={25} />
            <span>Shiori</span>
          </Link>
          <button type="button" ref={mobileCloseButton} className="workshop-icon-button workshop-mobile-close" aria-label={text.closeNavigation} onClick={closeMobileNav}>
            <WorkshopIcon name="close" />
          </button>
        </div>

        <div className="workshop-sidebar-scroll">
          <WorkshopNavigation activeView={search ? undefined : view} personalProjects={personalProjects} teams={teams}
            projectsByTeam={projectsByTeam} activeTeam={teamMode && view === 'recent' ? activeOrganizationId : undefined}
            activeProject={!search ? activeProject?.id : undefined} personalOpen={!teamMode && view === 'recent' && !search}
            badge={appearance.inboxBadge} unread={inbox.data?.unread ?? 0}
            onView={selectView} onProjects={() => selectDestination(personal?.id ?? '')}
            onTeam={selectDestination} onProject={selectProject} onNewTeam={addOrganization} />
        </div>

        <div className="workshop-profile">
          <AccountPopover user={user} onLogout={onLogout} theme={theme} setTheme={setTheme} side="above" expanded />
        </div>
      </aside>
      {mobileNavOpen && <button type="button" tabIndex={-1} className="workshop-navigation-scrim" onClick={closeMobileNav} aria-label={text.closeNavigation} />}

      <section className="workshop-main" aria-label={text.name}>
        <header className="workshop-toolbar">
          <button
            type="button"
            ref={mobileMenuButton}
            className="shell-island workshop-mobile-menu"
            aria-label={mobileNavOpen ? text.closeNavigation : text.showNavigation}
            aria-expanded={mobileNavOpen}
            aria-controls="workshop-sidebar"
            onClick={() => setMobileNavOpen((open) => !open)}
          >
            <WorkshopIcon name="menu" />
          </button>
          <div className="workshop-search" role="search">
            <WorkshopIcon name="search" />
            <input type="search" aria-label={text.search} placeholder={text.searchPlaceholder} value={query} maxLength={120}
              onChange={event => setQuery(event.target.value)}
              onKeyDown={event => { if (event.key === 'Escape') setQuery(''); }} />
            {query && <button type="button" className="workshop-icon-button" aria-label={text.clearSearch} onClick={() => setQuery('')}>
              <WorkshopIcon name="close" />
            </button>}
          </div>
          {directory && showBoardTools && (
            <div className="shell-island workshop-toolbar-actions">
              {scheduleScope && view === 'recent' && <Link className="workshop-icon-button" aria-label="Open Calendar" title="Open Calendar"
                to={'/workplace?' + new URLSearchParams({ view: 'calendar', scope: scheduleScope })}><WorkshopIcon name="calendar" /></Link>}
              {scheduleScope && canCreateMeeting && view === 'recent' && <button type="button" className="workshop-icon-button workshop-glass-control"
                aria-label="New Meeting" title="New Meeting" onClick={() => setMeetingScope({
                  value: scheduleScope, label: activeProject?.name ?? organization?.name ?? '',
                })}><WorkshopIcon name="camera" /></button>}
              {showAreaHome && organization && firstWorkspace && <button type="button" className="workshop-icon-button workshop-glass-control"
                aria-label="Restore Project Archive" title="Restore Project Archive"
                onClick={() => setArchiveDialog({ scope: organization.id, mode: 'restore' })}><WorkshopIcon name="restore" /></button>}
              {showTeamWorkspaceAction && <button type="button" className="workshop-icon-button" aria-label={text.newWorkspace}
                title={text.newWorkspace} onClick={addWorkspace}><WorkshopIcon name="folder" /></button>}
              {activeProject && defaultProject && view === 'recent' && <ProjectFilesActions
                onNewBoard={() => addResource('board')} onNewDoc={() => addResource('doc')} onNewSheet={() => addResource('sheet')}
                onNewPresentation={() => addResource('slides')}
                onImportBoard={() => setShowImport(true)} onImportDoc={() => setImportTarget({ kind: 'doc', project: activeProject })}
                onImportSheet={() => setImportTarget({ kind: 'sheet', project: activeProject })}
                onImportPresentation={() => setImportTarget({ kind: 'slides', project: activeProject })} />}
              {!activeProject && (!showAreaHome || !teamMode) && <button type="button" className="workshop-icon-button" aria-label={text.importBoard}
                title={text.importBoard} aria-expanded={showImport} onClick={() => setShowImport(open => !open)}><WorkshopIcon name="import" /></button>}
              {primaryAction && view === 'recent' && <button type="button" className="workshop-button workshop-button-primary" onClick={runPrimaryAction}
                aria-label={primaryAction.label} title={primaryAction.label}><WorkshopIcon name="plus" /><span>{primaryAction.label}</span></button>}
            </div>
          )}
        </header>

        <div className="workshop-content">
          <header className="workshop-page-heading">
            {scope && <p>{scope}</p>}
            <h1>{title}</h1>
            {activeProject && defaultProject && !search && view === 'recent' && <div className="shell-island workshop-project-branch-actions"
              role="group" aria-label="Project Actions">
              {organization?.kind === 'personal' && teamWorkspaces.length > 0 && <button type="button" className="workshop-icon-button workshop-glass-control"
                aria-label="Import to Team" title="Import to Team" onClick={() => setProjectDialog({ id: activeProject.id, mode: 'import' })}>
                <WorkshopIcon name="branch" />
              </button>}
              <button type="button" className="workshop-icon-button workshop-glass-control" aria-label="Project Sync & Versions" title="Project Sync & Versions"
                onClick={() => setProjectDialog({ id: activeProject.id, mode: 'sync' })}><WorkshopIcon name="sync" /></button>
              {activeProject.role === 'manager' && <button type="button" className="workshop-icon-button workshop-glass-control"
                aria-label="Export Project Archive" title="Export Project Archive"
                onClick={() => setArchiveDialog({ scope: activeProject.id, mode: 'export' })}><WorkshopIcon name="download" /></button>}
            </div>}
          </header>

          {actionError && (
            <div className="workshop-message workshop-message-error" role="alert">
              <p>{actionError}</p>
              <button type="button" className="workshop-icon-button" aria-label={text.dismissError} onClick={() => setActionError(null)}>
                <WorkshopIcon name="close" />
              </button>
            </div>
          )}

          {search ? (
            <WorkshopSearch query={search} teamId={teamMode && view === 'recent' ? organizationId ?? activeOrganizationId : undefined}
              teamName={teamMode && view === 'recent' ? organization?.name : undefined} onOpen={() => setQuery('')} />
          ) : view === 'inbox' ? (
            <WorkshopInbox user={user} teams={teams} data={inbox.data} loading={inbox.loading} error={inbox.error}
              selected={params.get('conversation') ?? undefined} onSelect={selectConversation} onChange={inbox.refresh} />
          ) : view === 'calendar' ? (
            <WorkshopCalendar key={[calendarDate, calendarItem, calendarScope].join(':')} teams={teams}
              projects={directory?.projects ?? noProjects} initialDate={calendarDate} initialItem={calendarItem} initialScope={calendarScope} />
          ) : view === 'recents' ? <WorkshopRecents /> : loading ? (
            <div className="workshop-loading" role="status">
              <p>{text.loading}</p>
              <div className="workshop-skeletons" aria-hidden="true"><span /><span /><span /></div>
            </div>
          ) : loadError ? (
            <div className="workshop-message workshop-message-error" role="alert">
              <div><strong>{text.loadError}</strong><p>{loadError}</p></div>
              <button type="button" className="workshop-button workshop-button-secondary" onClick={() => setAttempt((current) => current + 1)}>{text.retry}</button>
            </div>
          ) : showAreaHome && teamMode ? (
            organization ? <>
              <div className="workshop-team-overview">
                <TeamRelationships key={organization.id} teamId={organization.id} />
                <div className="workshop-team-details">
                  <ProjectList projects={organizationProjects} onOpen={selectProject} />
                  <TeamMembers key={organization.id} team={organization} currentUserId={user.id} focusedMember={params.get('member')}
                    onLeave={() => { selectView('inbox'); setAttempt(current => current + 1); }} />
                </div>
              </div>
            </> : <p className="workshop-inline-empty">{organizationId ? 'This team is unavailable.' : 'Create a team or accept an invitation.'}</p>
          ) : (
            <>
              {showAreaHome && organization && <ProjectList projects={organizationProjects} onOpen={selectProject} />}
              {teamMode && organization && activeProject?.role === 'manager' && <ProjectAccess key={activeProject.id}
                project={activeProject} teamId={organization.id} currentUserId={user.id}
                onChange={() => setAttempt(current => current + 1)} />}
              <div className="workshop-collection-bar">
                <p role="status">{formatNumber(entries.length)} {entries.length === 1 ? 'file' : 'files'}</p>
                <div className="workshop-collection-controls">
                  <label className="workshop-sort">
                    <select aria-label={text.sort} value={sort} onChange={(event) => setSort(event.target.value === 'name' ? 'name' : 'updated')}>
                      <option value="updated">{text.updated}</option>
                      <option value="name">{text.nameSort}</option>
                    </select>
                  </label>
                  <div className="shell-island workshop-layout-toggle" role="group" aria-label={text.layout}>
                    <button type="button" className="workshop-icon-button" aria-label={text.grid} aria-pressed={layout === 'grid'} onClick={() => setLayout('grid')}>
                      <WorkshopIcon name="grid" />
                    </button>
                    <button type="button" className="workshop-icon-button" aria-label={text.list} aria-pressed={layout === 'list'} onClick={() => setLayout('list')}>
                      <WorkshopIcon name="list" />
                    </button>
                  </div>
                </div>
              </div>
              {entries.length > 0 ? (
                <BoardCollection entries={entries} theme={isDark ? 'dark' : 'light'} layout={layout} busyBoards={busyBoards} menuId={menuId} onMenuChange={setMenuId} onAction={handleBoardAction} />
              ) : (
                <div className="workshop-empty">
                  <span className="workshop-empty-icon" aria-hidden="true"><WorkshopIcon name={activeProject ? 'board' : collectionIcons[collectionView]} /></span>
                  <h2>{activeProject ? 'No files yet' : empty.title}</h2>
                  <p>{activeProject && defaultProject ? 'Create or import a file in this project.' : activeProject ? 'Project files will appear here.' : empty.description}</p>
                  {primaryAction && (activeProject || view === 'recent') && (
                    <button type="button" className="workshop-button workshop-button-secondary" onClick={runPrimaryAction}>
                      <WorkshopIcon name="plus" /> {primaryAction.label}
                    </button>
                  )}
                </div>
              )}
            </>
          )}
        </div>
      </section>

      {notice && <div className="workshop-toast" role="status"><WorkshopIcon name="check" /> {notice}</div>}
      {dialogProject && projectDialog?.mode === 'import' && <ImportProjectDialog key={dialogProject.id} project={dialogProject} workspaces={teamWorkspaces}
        onClose={() => setProjectDialog(undefined)} onImported={(id, organizationId) => {
          setProjectDialog(undefined);
          selectDestination(organizationId, id);
          setAttempt(current => current + 1);
        }} />}
      {dialogProject && projectDialog?.mode === 'sync' && <ProjectBranchDialog key={dialogProject.id} project={dialogProject}
        onClose={() => setProjectDialog(undefined)} onChange={() => {
          void getDirectory().then(data => setLoad({ key, directory: data })).catch(() => undefined);
        }} />}
      {archiveDialog?.mode === 'export' && activeProject?.role === 'manager' && archiveDialog.scope === activeProject.id
        && <ExportProjectArchiveDialog project={activeProject} onClose={() => setArchiveDialog(undefined)} onExported={() => {
          setArchiveDialog(undefined);
          setNotice('Project archive downloaded.');
        }} />}
      {archiveDialog?.mode === 'restore' && organization && archiveDialog.scope === organization.id && firstWorkspace
        && <RestoreProjectArchiveDialog key={organization.id} label={organization.kind === 'team' ? organization.name : 'Personal Projects'}
          teamId={organization.kind === 'team' ? organization.id : undefined} actorId={user.id}
          workspaces={organizationWorkspaces} initialWorkspaceId={firstWorkspace.id}
          onClose={() => setArchiveDialog(undefined)} onRestored={project => {
            setArchiveDialog(undefined);
            selectDestination(organization.id, project.id);
            setAttempt(current => current + 1);
            setNotice('Project restored.');
          }} />}
      {meetingScope && <MeetingEditor scopes={[meetingScope]} onClose={() => setMeetingScope(undefined)} onCreated={id => {
        setMeetingScope(undefined);
        navigate(meetingPath(id), { state: { workshop: location.pathname + location.search } });
      }} />}
      {importTarget && <ProjectImportDialog kind={importTarget.kind} projectId={importTarget.project.id} projectName={importTarget.project.name}
        onClose={() => setImportTarget(undefined)} onImported={(id, warnings) => { setImportTarget(undefined); openResource(importTarget.kind, id, warnings); }} />}
      {showImport && <BoardFilesPanel onClose={() => setShowImport(false)} onOpenBoard={id => navigate(`/board/${encodeURIComponent(id)}`)} />}
      {modal && (
        <WorkshopDialog
          title={modal.title}
          submitLabel={modal.submitLabel}
          field={modal.field}
          selection={modal.selection}
          busy={dialogBusy}
          error={dialogError}
          returnFocus={modal.returnFocus}
          onClose={() => setModal(null)}
          onSubmit={(name, selectionId) => void submitModal(name, selectionId)}
        />
      )}
    </main>
  );
}
