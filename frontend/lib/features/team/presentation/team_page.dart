import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/team_controllers.dart';
import '../data/team_repository.dart';

void _snack(BuildContext context, String text) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));

void _error(BuildContext context, Object e) => _snack(context, ApiException.from(e).message);

/// More → People & access: members (add with a one-time password, role, title, enable/disable,
/// reset password, remove) and roles (permission matrix). Tabs the role cannot view are left out.
class TeamPage extends ConsumerStatefulWidget {
  const TeamPage({super.key});

  @override
  ConsumerState<TeamPage> createState() => _TeamPageState();
}

class _TeamPageState extends ConsumerState<TeamPage> with TickerProviderStateMixin {
  TabController? _tc;
  int _len = 0;

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final tabs = [
      if (ref.watch(canProvider('members.view'))) 'members',
      if (ref.watch(canProvider('roles.view'))) 'roles',
    ];
    if (_tc == null || tabs.length != _len) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this)..addListener(() => setState(() {}));
      _len = tabs.length;
    }
    final current = tabs.isEmpty ? '' : tabs[_tc!.index.clamp(0, tabs.length - 1)];
    final fab = switch (current) {
      'members' when ref.watch(canProvider('members.create')) => AdaptiveFab(
        key: const Key('team-add-member'),
        onPressed: () => addMember(context, ref),
        icon: Icons.person_add_alt,
        label: l.addMember,
      ),
      'roles' when ref.watch(canProvider('roles.create')) => AdaptiveFab(
        key: const Key('team-add-role'),
        onPressed: () => context.push('/settings/team/role'),
        icon: Icons.add,
        label: l.addRole,
      ),
      _ => null,
    };
    return Scaffold(
      appBar: AppBar(
        title: Text(l.team),
        bottom: tabs.length < 2
            ? null
            : TabBar(
                controller: _tc,
                tabs: [for (final t in tabs) Tab(text: t == 'members' ? l.members : l.roles)],
              ),
      ),
      floatingActionButton: fab,
      body: tabs.isEmpty
          ? EmptyState(icon: Icons.lock_outline, title: l.team)
          : TabBarView(
              controller: _tc,
              children: [for (final t in tabs) t == 'members' ? const _MembersList() : const _RolesList()],
            ),
    );
  }
}

class _MembersList extends ConsumerWidget {
  const _MembersList();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(membersProvider);
    final ctrl = ref.read(membersProvider.notifier);
    return ContentWidth(
      child: PagedListView<Member>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: SearchFilterBar(
          hint: l.search,
          onSearch: (q) => ctrl.setQuery(state.query.copyWith(q: q, sort: q.isEmpty ? 'name' : 'relevance')),
        ),
        empty: EmptyState(icon: Icons.groups_outlined, title: l.noMembers),
        itemBuilder: (c, m) => Card(
          child: ListTile(
            key: Key('member-${m.name}'),
            leading: Icon(m.isOwner ? Icons.verified_user_outlined : Icons.person_outline),
            title: Text(m.name),
            subtitle: Text(
              [
                m.roleName,
                if (m.title.isNotEmpty) m.title,
                m.username,
                if (!m.active) l.memberInactive,
                if (m.active && m.mustChangePassword) l.mustChangePw,
              ].join(' · '),
            ),
            onTap: () => showMemberSheet(context, ref, m),
          ),
        ),
      ),
    );
  }
}

/// Add-member dialog → server creates the account → the one-time password is shown.
Future<void> addMember(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final List<Role> roles;
  final String code;
  try {
    roles = await ref.read(rolesProvider.future);
    code = (await ref.read(orgInfoProvider.future))['code'] as String? ?? '';
  } catch (e) {
    if (context.mounted) _error(context, e);
    return;
  }
  if (!context.mounted) return;
  final isOwner = ref.read(orgAccessProvider).value?.isOwner ?? false;
  final choices = [
    for (final r in roles)
      if (!r.isOwner || isOwner) r,
  ];
  final name = TextEditingController(), login = TextEditingController(), title = TextEditingController();
  String? roleId;
  var adult = false;
  final body = await showDialog<Map<String, dynamic>>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) {
        final ok = name.text.trim().isNotEmpty && login.text.trim().isNotEmpty && roleId != null && adult;
        return AlertDialog(
          title: Text(l.addMember),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                key: const Key('member-name'),
                controller: name,
                autofocus: true,
                decoration: InputDecoration(labelText: l.name),
                onChanged: (_) => set(() {}),
              ),
              TextField(
                key: const Key('member-login'),
                controller: login,
                autocorrect: false,
                inputFormatters: [FilteringTextInputFormatter.allow(RegExp(r'[A-Za-z0-9._-]'))],
                decoration: InputDecoration(
                  labelText: l.memberLogin,
                  helperText: l.memberLoginHelp(code),
                  helperMaxLines: 2,
                ),
                onChanged: (_) => set(() {}),
              ),
              DropdownButtonFormField<String>(
                key: const Key('member-role'),
                initialValue: roleId,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.memberRole),
                items: [
                  for (final r in choices)
                    DropdownMenuItem(
                      value: r.id,
                      child: Text(r.name, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => roleId = v),
              ),
              TextField(
                controller: title,
                decoration: InputDecoration(labelText: l.memberTitle),
              ),
              CheckboxListTile(
                key: const Key('member-age'),
                contentPadding: EdgeInsets.zero,
                value: adult,
                title: Text(l.memberAge),
                onChanged: (v) => set(() => adult = v ?? false),
              ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(l.cancel)),
            FilledButton(
              key: const Key('member-save'),
              onPressed: !ok
                  ? null
                  : () => Navigator.of(dc).pop({
                      'name': name.text.trim(),
                      'login': login.text.trim(),
                      'role_id': roleId,
                      if (title.text.trim().isNotEmpty) 'title': title.text.trim(),
                      'age_confirmed': true,
                    }),
              child: Text(l.save),
            ),
          ],
        );
      },
    ),
  );
  if (body == null || !context.mounted) return;
  try {
    final (m, pw) = await ref.read(teamRepositoryProvider).addMember(body);
    ref.invalidate(rolesProvider);
    await ref.read(membersProvider.notifier).refresh();
    if (context.mounted) await showPassword(context, m.name, m.username, pw);
  } catch (e) {
    if (context.mounted) _error(context, e);
  }
}

/// Username + temporary password, once, with copy buttons.
Future<void> showPassword(BuildContext context, String name, String username, String password) {
  final l = AppLocalizations.of(context);
  Widget row(String label, String value, Key key) => ListTile(
    contentPadding: EdgeInsets.zero,
    title: Text(label),
    subtitle: SelectableText(
      value,
      key: key,
      style: const TextStyle(fontFamily: 'monospace', fontSize: 18),
    ),
    trailing: IconButton(
      tooltip: l.copy,
      icon: const Icon(Icons.copy),
      onPressed: () async {
        await Clipboard.setData(ClipboardData(text: value));
        if (context.mounted) _snack(context, l.copied);
      },
    ),
  );
  return showDialog<void>(
    context: context,
    barrierDismissible: false,
    builder: (dc) => AlertDialog(
      title: Text(l.tempPasswordTitle),
      scrollable: true,
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(l.tempPasswordBody(name)),
          const SizedBox(height: Tokens.sm),
          row(l.memberLogin, username, const Key('member-username')),
          row(l.tempPasswordTitle, password, const Key('member-password')),
        ],
      ),
      actions: [
        FilledButton(key: const Key('member-done'), onPressed: () => Navigator.of(dc).pop(), child: Text(l.done)),
      ],
    ),
  );
}

/// Member actions: role, title, can sign in, reset password, remove. The server refuses changes
/// to yourself, to an owner (unless you are one) and removing the last owner, with a message.
Future<void> showMemberSheet(BuildContext context, WidgetRef ref, Member m) async {
  final l = AppLocalizations.of(context);
  final canEdit = ref.read(canProvider('members.edit'));
  final canDelete = ref.read(canProvider('members.delete'));
  List<Role> roles = const [];
  if (canEdit) {
    try {
      roles = await ref.read(rolesProvider.future);
    } catch (_) {} // roles.view missing: the role cannot be changed here
  }
  if (!context.mounted) return;
  final isOwner = ref.read(orgAccessProvider).value?.isOwner ?? false;
  final title = TextEditingController(text: m.title);
  var roleId = m.roleId;
  var active = m.active;
  final repo = ref.read(teamRepositoryProvider);

  Future<void> run(BuildContext sc, Future<void> Function() f) async {
    try {
      await f();
      if (sc.mounted) Navigator.of(sc).pop();
      await ref.read(membersProvider.notifier).refresh();
      ref.invalidate(rolesProvider);
    } catch (e) {
      if (sc.mounted) _error(sc, e);
    }
  }

  Future<bool> confirm(BuildContext sc, String text, String action) async =>
      await showDialog<bool>(
        context: sc,
        builder: (dc) => AlertDialog(
          content: Text(text),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('confirm-ok'),
              onPressed: () => Navigator.of(dc).pop(true),
              child: Text(action),
            ),
          ],
        ),
      ) ==
      true;

  await showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (sc) => StatefulBuilder(
      builder: (sc, set) => SafeArea(
        child: Padding(
          padding: EdgeInsets.fromLTRB(Tokens.md, 0, Tokens.md, MediaQuery.viewInsetsOf(sc).bottom + Tokens.md),
          child: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Text(m.name, style: Theme.of(sc).textTheme.titleLarge),
                Text(m.username, style: Theme.of(sc).textTheme.bodySmall),
                if (canEdit && roles.isNotEmpty)
                  DropdownButtonFormField<String>(
                    key: const Key('member-sheet-role'),
                    initialValue: roles.any((r) => r.id == roleId) ? roleId : null,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.memberRole),
                    items: [
                      for (final r in roles)
                        if (!r.isOwner || isOwner || r.id == m.roleId)
                          DropdownMenuItem(
                            value: r.id,
                            child: Text(r.name, overflow: TextOverflow.ellipsis),
                          ),
                    ],
                    onChanged: (v) => set(() => roleId = v ?? roleId),
                  )
                else
                  ListTile(contentPadding: EdgeInsets.zero, title: Text(l.memberRole), subtitle: Text(m.roleName)),
                if (canEdit) ...[
                  TextField(
                    key: const Key('member-sheet-title'),
                    controller: title,
                    decoration: InputDecoration(labelText: l.memberTitle),
                  ),
                  SwitchListTile(
                    key: const Key('member-sheet-active'),
                    contentPadding: EdgeInsets.zero,
                    title: Text(l.memberActive),
                    value: active,
                    onChanged: (v) => set(() => active = v),
                  ),
                  const SizedBox(height: Tokens.sm),
                  FilledButton(
                    key: const Key('member-sheet-save'),
                    onPressed: () => run(sc, () async {
                      await repo.updateMember(m.id, {
                        'version': m.version,
                        if (roleId != m.roleId) 'role_id': roleId,
                        if (title.text.trim() != m.title) 'title': title.text.trim(),
                        if (active != m.active) 'active': active,
                      });
                    }),
                    child: Text(l.save),
                  ),
                  const SizedBox(height: Tokens.sm),
                  OutlinedButton.icon(
                    key: const Key('member-sheet-reset'),
                    icon: const Icon(Icons.key_outlined),
                    label: Text(l.resetPassword),
                    onPressed: () async {
                      if (!await confirm(sc, l.resetPasswordConfirm, l.resetPassword)) return;
                      try {
                        final pw = await repo.resetPassword(m.id);
                        if (sc.mounted) Navigator.of(sc).pop();
                        if (context.mounted) await showPassword(context, m.name, m.username, pw);
                        await ref.read(membersProvider.notifier).refresh();
                      } catch (e) {
                        if (sc.mounted) _error(sc, e);
                      }
                    },
                  ),
                ],
                if (canDelete)
                  TextButton.icon(
                    key: const Key('member-sheet-remove'),
                    style: TextButton.styleFrom(foregroundColor: Theme.of(sc).colorScheme.error),
                    icon: const Icon(Icons.person_remove_outlined),
                    label: Text(l.removeMember),
                    onPressed: () async {
                      if (!await confirm(sc, l.removeMemberConfirm(m.name), l.removeMember)) return;
                      if (sc.mounted) await run(sc, () => repo.removeMember(m.id));
                    },
                  ),
              ],
            ),
          ),
        ),
      ),
    ),
  );
  title.dispose();
}

class _RolesList extends ConsumerWidget {
  const _RolesList();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final roles = ref.watch(rolesProvider);
    return ContentWidth(
      child: roles.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) =>
            ErrorState(message: ApiException.from(e).message, onRetry: () => ref.invalidate(rolesProvider)),
        data: (items) => RefreshIndicator(
          onRefresh: () => ref.refresh(rolesProvider.future),
          child: ListView(
            padding: const EdgeInsets.only(bottom: fabClearance),
            children: [
              for (final r in items)
                Card(
                  child: ListTile(
                    key: Key('role-${r.name}'),
                    leading: Icon(r.isOwner ? Icons.verified_user_outlined : Icons.badge_outlined),
                    title: Text(r.name),
                    subtitle: Text(
                      [
                        l.roleMembers(r.members),
                        if (r.seeMoney) l.group_money,
                        if (r.visibility == 'assigned') l.visibilityAssigned,
                      ].join(' · '),
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => context.push('/settings/team/role?id=${r.id}'),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}
