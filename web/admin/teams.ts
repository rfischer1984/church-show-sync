// The Teams page: teams and their members, and Find a team service.

import { $, actionButton, emptyNote, messenger, nameAndEmail, h } from './dom.js';
import { activityList } from './activity.js';
import { adminAction, api, errorText, type Current } from './api.js';
import type { Permission, ServiceActivity, ServicePermissions, Team, TeamMember, TeamMembers, TeamService, TeamServices, Teams } from './types.js';

const teamsUrl = '/v1/admin/teams';
const membersUrl = (team: string): string => teamsUrl + '/' + encodeURIComponent(team) + '/members';

const teamMessage = messenger($('teams-msg'));

function teamAction(action: (current: Current) => Promise<void>): Promise<void> {
  return adminAction('team-fields', teamMessage, action);
}

async function loadTeams(current: Current, selected = $<HTMLSelectElement>('team-picker').value): Promise<void> {
  const { teams } = await api<Teams>('GET', teamsUrl);
  if (!current()) return;
  const picker = $<HTMLSelectElement>('team-picker');
  picker.replaceChildren(...teams.map((team: Team) => new Option(team.name, team.id)));
  picker.disabled = !teams.length;
  if (teams.some(team => team.id === selected)) picker.value = selected;
  await loadTeamMembers(current);
  if (current() && !teams.length) teamMessage('Create a team to start adding members.');
}

function renderTeamRoster(url: string, members: TeamMember[]): void {
  const box = $('team-roster');
  if (!members.length) {
    box.replaceChildren(emptyNote('No members yet.'));
    return;
  }
  const table = h('table');
  table.innerHTML = '<thead><tr><th scope="col">Member</th><th scope="col">Role</th><th scope="col">Actions</th></tr></thead>';
  const body = table.createTBody();
  for (const member of members) {
    const row = body.insertRow();
    const name = row.insertCell();
    name.className = 'team-member-name';
    name.append(nameAndEmail(member.name, member.email));
    row.insertCell().textContent = (member.lead ? 'Team Lead' : 'Member') + (member.disabled ? ' · Account off' : '');
    const actions = h('div', { className: 'team-actions' });
    row.insertCell().append(actions);
    const memberUrl = url + '/' + encodeURIComponent(member.id);
    if (!member.disabled) {
      actions.append(actionButton(member.lead ? 'Make Member' : 'Make Team Lead', () =>
        void teamAction(async current => {
          await api('PUT', memberUrl, { lead: !member.lead });
          if (current()) await loadTeamMembers(current);
        })));
    }
    actions.append(actionButton('Remove', () => {
      if (!confirm('Remove ' + member.name + ' (' + member.email + ') from this team?')) return;
      void teamAction(async current => {
        await api('DELETE', memberUrl);
        if (current()) await loadTeamMembers(current);
      });
    }, true));
  }
  box.replaceChildren(h('div', { className: 'wrap' }, table));
}

async function loadTeamMembers(current: Current): Promise<void> {
  $('team-members').hidden = true;
  const team = $<HTMLSelectElement>('team-picker').value;
  if (!team) return;
  const url = membersUrl(team);
  const [roster, candidates] = await Promise.all([api<TeamMembers>('GET', url), api<TeamMembers>('GET', url + '/candidates')]);
  if (!current()) return;
  renderTeamRoster(url, roster.members);
  $('team-candidate').replaceChildren(new Option('Choose an account', ''), ...candidates.members.map(
    member => new Option(member.name + ' (' + member.email + ')', member.id),
  ));
  $('team-add').hidden = !candidates.members.length;
  $<HTMLInputElement>('team-add-lead').checked = false;
  $('team-members').hidden = false;
}

$('refresh-teams').addEventListener('click', () => void teamAction(loadTeams));
$('team-picker').addEventListener('change', () => void teamAction(loadTeamMembers));
$('create-team').addEventListener('submit', event => {
  event.preventDefault();
  void teamAction(async current => {
    const team = await api<Team>('POST', teamsUrl, { name: $<HTMLInputElement>('team-name').value });
    if (!current()) return;
    $<HTMLFormElement>('create-team').reset();
    await loadTeams(current, team.id);
  });
});
$('team-add').addEventListener('submit', event => {
  event.preventDefault();
  void teamAction(async current => {
    const url = membersUrl($<HTMLSelectElement>('team-picker').value) + '/' + encodeURIComponent($<HTMLSelectElement>('team-candidate').value);
    await api('PUT', url, { lead: $<HTMLInputElement>('team-add-lead').checked });
    if (current()) await loadTeamMembers(current);
  });
});

export function resetTeams(): void {
  const picker = $<HTMLSelectElement>('team-picker');
  picker.replaceChildren();
  picker.disabled = true;
  $('team-members').hidden = true;
  $('team-roster').replaceChildren();
  $('team-candidate').replaceChildren();
  $<HTMLFormElement>('create-team').reset();
  $<HTMLFieldSetElement>('team-fields').disabled = false;
  teamMessage('');
  resetServices();
}

export function showTeams(): void {
  void teamAction(loadTeams);
  void serviceAction(loadServiceDirectory);
}

// ------------------------------------------------------------------ Find a team service

const permissionLabels: Record<Permission, string> = { view: 'Can view', comment: 'Can comment', edit: 'Can edit' };
let serviceDirectory: TeamService[] = [];

const serviceMessage = messenger($('service-msg'));

function serviceAction(action: (current: Current) => Promise<void>): Promise<void> {
  return adminAction('service-fields', serviceMessage, action);
}

function clearServiceDetails(): void {
  $('service-details').hidden = true;
  $('service-owner').textContent = '';
  $('service-permissions').replaceChildren();
  $('transfer-target').replaceChildren();
  $('transfer-service').hidden = true;
  $('service-activity').replaceChildren();
}

function resetServices(): void {
  serviceDirectory = [];
  $('service-team').replaceChildren();
  $<HTMLInputElement>('service-search').value = '';
  const picker = $<HTMLSelectElement>('service-picker');
  picker.replaceChildren();
  picker.disabled = true;
  $<HTMLFieldSetElement>('service-fields').disabled = false;
  clearServiceDetails();
  serviceMessage('');
}

async function loadServiceDirectory(current: Current): Promise<void> {
  const { services } = await api<TeamServices>('GET', '/v1/admin/team-services');
  if (!current()) return;
  serviceDirectory = services;
  const teamPicker = $<HTMLSelectElement>('service-team');
  const selectedTeam = teamPicker.value;
  const teams = new Map(services.map(service => [service.team_id, service.team_name]));
  teamPicker.replaceChildren(new Option('All teams', ''), ...Array.from(teams, ([id, name]) => new Option(name, id)));
  if (teams.has(selectedTeam)) teamPicker.value = selectedTeam;
  filterServices();
  await loadServiceDetails(current);
}

function serviceOccurrence(service: TeamService): string {
  return [service.name, service.date, service.time].filter(Boolean).join(' · ');
}

function filterServices(): void {
  const team = $<HTMLSelectElement>('service-team').value;
  const search = $<HTMLInputElement>('service-search').value.trim().toLocaleLowerCase();
  const services = serviceDirectory.filter(service =>
    (!team || service.team_id === team) && service.name.toLocaleLowerCase().includes(search),
  );
  const picker = $<HTMLSelectElement>('service-picker');
  const selected = picker.value;
  picker.replaceChildren(
    new Option(services.length ? 'Choose a service' : 'No matching services', ''),
    ...services.map(service => new Option(
      serviceOccurrence(service) + ' · ' + service.team_name + ' · ' + service.owner_name, service.id,
    )),
  );
  picker.disabled = !services.length;
  if (services.some(service => service.id === selected)) picker.value = selected;
  if (picker.value !== selected) clearServiceDetails();
}

function selectedService(): TeamService | undefined {
  return serviceDirectory.find(service => service.id === $<HTMLSelectElement>('service-picker').value);
}

function serviceUrl(service: TeamService): string {
  return '/v1/teams/' + encodeURIComponent(service.team_id) + '/services/' + encodeURIComponent(service.id);
}

function renderPermissions(service: TeamService, permissions: ServicePermissions, roster: TeamMember[]): void {
  const { members, owner_id: ownerId } = permissions;
  const labels = new Map(roster.map(member => [member.id, member.name + ' (' + member.email + ')']));
  const label = (member: { id: string; name: string }): string => labels.get(member.id) || member.name;
  const owner = members.find(member => member.id === ownerId);
  $('service-owner').textContent = 'Owner · ' + (
    labels.get(ownerId) || owner?.name || (service.owner_id === ownerId ? service.owner_name : 'Refresh to see the current owner')
  );

  if (members.length) {
    const table = h('table');
    table.innerHTML = '<thead><tr><th scope="col">Member</th><th scope="col">Service permission</th></tr></thead>';
    const body = table.createTBody();
    for (const member of members) {
      const row = body.insertRow();
      const name = row.insertCell();
      name.className = 'team-member-name';
      name.textContent = label(member);
      const cell = row.insertCell();
      if (member.id === ownerId) {
        cell.textContent = 'Owner';
        continue;
      }
      const form = h('form', { className: 'service-permission' });
      const select = h('select', { attrs: { 'aria-label': 'Permission for ' + label(member) } });
      select.append(...Object.entries(permissionLabels).map(([value, text]) => new Option(text, value)));
      select.value = member.permission;
      const save = h('button', { text: 'Save', attrs: { type: 'submit', 'aria-label': 'Save permission for ' + label(member) } });
      save.disabled = true;
      select.addEventListener('change', () => { save.disabled = select.value === member.permission; });
      form.addEventListener('submit', event => {
        event.preventDefault();
        const permission = select.value;
        if (!Object.hasOwn(permissionLabels, permission) || permission === member.permission) return;
        void serviceAction(async current => {
          await api('PUT', serviceUrl(service) + '/permissions', { user_id: member.id, permission }, false);
          if (current()) await loadServiceDetails(current);
          if (current()) serviceMessage('Permission saved.');
        });
      });
      form.append(select, save);
      cell.append(form);
    }
    $('service-permissions').replaceChildren(table);
  } else {
    $('service-permissions').textContent = 'This team has no active members.';
  }

  const targets = members.filter(member => member.id !== ownerId);
  $('transfer-target').replaceChildren(
    new Option('Choose a team member', ''), ...targets.map(member => new Option(label(member), member.id)),
  );
  $('transfer-service').hidden = !targets.length;
}

async function loadServiceDetails(current: Current): Promise<void> {
  clearServiceDetails();
  const service = selectedService();
  if (!service) return;
  const url = serviceUrl(service);
  const [permissions, roster, activity] = await Promise.allSettled([
    api<ServicePermissions>('GET', url + '/permissions'),
    api<TeamMembers>('GET', membersUrl(service.team_id)),
    api<ServiceActivity>('GET', url + '/activity'),
  ]);
  if (!current()) return;
  if (permissions.status === 'fulfilled') {
    renderPermissions(service, permissions.value, roster.status === 'fulfilled' ? roster.value.members : []);
  } else {
    $('service-permissions').textContent = errorText(permissions.reason);
  }
  if (activity.status === 'fulfilled') $('service-activity').replaceChildren(activityList(activity.value.events));
  else $('service-activity').textContent = errorText(activity.reason);
  $('service-details').hidden = false;
}

$('service-team').addEventListener('change', filterServices);
$('service-search').addEventListener('input', filterServices);
$('service-picker').addEventListener('change', () => void serviceAction(loadServiceDetails));
$('refresh-services').addEventListener('click', () => void serviceAction(loadServiceDirectory));
$('transfer-service').addEventListener('submit', event => {
  event.preventDefault();
  const service = selectedService();
  const target = $<HTMLSelectElement>('transfer-target').selectedOptions[0];
  if (!service || !target?.value) return;
  const confirmed = confirm('Transfer ownership of ' + serviceOccurrence(service) + ' in ' + service.team_name + ' to ' + target.text + '?');
  if (!confirmed) return;
  void serviceAction(async current => {
    await api('POST', serviceUrl(service) + '/owner', { user_id: target.value }, false);
    if (current()) await loadServiceDirectory(current);
    if (current()) serviceMessage('Ownership transferred.');
  });
});
