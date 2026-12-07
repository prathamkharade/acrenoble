import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/team_controllers.dart';
import '../data/team_repository.dart';

const _groups = ['farm', 'work', 'stock', 'money', 'people', 'assets', 'records', 'admin'];

String groupLabel(AppLocalizations l, String g) => switch (g) {
  'farm' => l.group_farm,
  'work' => l.group_work,
  'stock' => l.group_stock,
  'money' => l.group_money,
  'people' => l.group_people,
  'assets' => l.group_assets,
  'records' => l.group_records,
  'admin' => l.group_admin,
  _ => g,
};

String actionLabel(AppLocalizations l, String a) => switch (a) {
  'view' => l.action_view,
  'create' => l.action_create,
  'edit' => l.action_edit,
  'delete' => l.action_delete,
  'approve' => l.action_approve,
  'export' => l.action_export,
  _ => a,
};

/// "tasks_assign" → "Tasks assign" (module keys are the API's names).
String moduleLabel(String key) => key.isEmpty ? key : key[0].toUpperCase() + key.substring(1).replaceAll('_', ' ');

/// Create or edit a role: name, see money, visibility and the permission matrix (module × action).
/// Any action other than view also ticks view; unticking view clears the module. The owner role
/// is shown read-only.
class RolePage extends ConsumerStatefulWidget {
  const RolePage({super.key, this.roleId});
  final String? roleId;

  @override
  ConsumerState<RolePage> createState() => _RolePageState();
}

class _RolePageState extends ConsumerState<RolePage> {
  final _name = TextEditingController();
  Role? _role;
  Set<String> _codes = {};
  bool _money = false;
  String _visibility = 'all';
  bool _loaded = false;
  bool _saving = false;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  void _load(List<Role> roles) {
    if (_loaded) return;
    _loaded = true;
    final r = roles.where((x) => x.id == widget.roleId).firstOrNull;
    if (r == null) return;
    _role = r;
    _name.text = r.name;
    _codes = r.permissions;
    _money = r.seeMoney;
    _visibility = r.visibility;
  }

  void _toggle(PermModule m, String action, bool on) => setState(() {
    final code = '${m.key}.$action';
    if (on) {
      _codes.add(code);
      if (action != 'view') _codes.add('${m.key}.view');
    } else if (action == 'view') {
      _codes.removeWhere((c) => c.startsWith('${m.key}.'));
    } else {
      _codes.remove(code);
    }
  });

  Future<void> _save() async {
    if (_name.text.trim().isEmpty) return;
    setState(() => _saving = true);
    try {
      await ref.read(teamRepositoryProvider).saveRole(_role?.id, {
        'name': _name.text.trim(),
        'permissions': (_codes.toList()..sort()),
        'see_money': _money,
        'visibility': _visibility,
        if (_role != null) 'version': _role!.version,
      });
      ref.invalidate(rolesProvider);
      ref.invalidate(orgAccessProvider); // own role may have changed for others; cheap to reload
      if (mounted) context.pop();
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _delete() async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        content: Text(l.deleteRoleConfirm),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('confirm-ok'),
            onPressed: () => Navigator.of(dc).pop(true),
            child: Text(l.delete),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      await ref.read(teamRepositoryProvider).deleteRole(_role!.id);
      ref.invalidate(rolesProvider);
      if (mounted) context.pop();
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final roles = widget.roleId == null ? const AsyncData(<Role>[]) : ref.watch(rolesProvider);
    final modules = ref.watch(permModulesProvider);
    if (roles.hasValue) _load(roles.value!);
    final locked = _role?.isOwner ?? false;
    final canWrite = !locked && ref.watch(canProvider(_role == null ? 'roles.create' : 'roles.edit'));
    final canDelete = _role != null && !locked && ref.watch(canProvider('roles.delete'));
    return Scaffold(
      appBar: AppBar(
        title: Text(_role?.name ?? l.addRole),
        actions: [
          if (canDelete)
            IconButton(
              key: const Key('role-delete'),
              tooltip: l.delete,
              icon: const Icon(Icons.delete_outline),
              onPressed: _delete,
            ),
        ],
      ),
      body: switch ((roles, modules)) {
        (AsyncError(:final error), _) || (_, AsyncError(:final error)) => ErrorState(
          message: ApiException.from(error).message,
          onRetry: () => ref
            ..invalidate(rolesProvider)
            ..invalidate(permModulesProvider),
        ),
        (AsyncData(), AsyncData(value: final mods)) => ContentWidth(
          child: ListView(
            padding: const EdgeInsets.all(Tokens.md),
            children: [
              if (locked) ...[Text(l.ownerRoleLocked), const SizedBox(height: Tokens.sm)],
              TextField(
                key: const Key('role-name'),
                controller: _name,
                enabled: canWrite,
                decoration: InputDecoration(labelText: l.roleName),
              ),
              SwitchListTile(
                key: const Key('role-money'),
                contentPadding: EdgeInsets.zero,
                title: Text(l.seeMoney),
                value: locked || _money,
                onChanged: canWrite ? (v) => setState(() => _money = v) : null,
              ),
              DropdownButtonFormField<String>(
                initialValue: _visibility,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.visibility),
                items: [
                  DropdownMenuItem(value: 'all', child: Text(l.visibilityAll)),
                  DropdownMenuItem(value: 'assigned', child: Text(l.visibilityAssigned)),
                ],
                onChanged: canWrite ? (v) => setState(() => _visibility = v ?? 'all') : null,
              ),
              const SizedBox(height: Tokens.md),
              Text(l.permissions, style: Theme.of(context).textTheme.titleMedium),
              for (final g in _groups)
                if (mods.any((m) => m.group == g))
                  ExpansionTile(
                    key: Key('role-group-$g'),
                    tilePadding: EdgeInsets.zero,
                    title: Text(groupLabel(l, g)),
                    subtitle: Text(
                      '${mods.where((m) => m.group == g && (locked || _codes.contains('${m.key}.view'))).length}'
                      ' / ${mods.where((m) => m.group == g).length}',
                    ),
                    children: [
                      for (final m in mods.where((m) => m.group == g))
                        Padding(
                          padding: const EdgeInsets.only(bottom: Tokens.sm),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                moduleLabel(m.key) + (m.money ? ' (${l.group_money})' : ''),
                                style: Theme.of(context).textTheme.labelLarge,
                              ),
                              Wrap(
                                spacing: Tokens.xs,
                                runSpacing: Tokens.xs,
                                children: [
                                  for (final a in m.actions)
                                    FilterChip(
                                      key: Key('perm-${m.key}.$a'),
                                      label: Text(actionLabel(l, a)),
                                      selected: locked || _codes.contains('${m.key}.$a'),
                                      onSelected: canWrite ? (v) => _toggle(m, a, v) : null,
                                    ),
                                ],
                              ),
                            ],
                          ),
                        ),
                    ],
                  ),
              const SizedBox(height: Tokens.md),
              if (canWrite)
                FilledButton(key: const Key('role-save'), onPressed: _saving ? null : _save, child: Text(l.save)),
            ],
          ),
        ),
        _ => const Center(child: CircularProgressIndicator()),
      },
    );
  }
}
