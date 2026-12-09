import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../auth/application/auth_controller.dart';
import '../application/admin_controllers.dart';
import '../data/admin_repository.dart';
import 'admin_demo.dart';
import 'admin_legal.dart';
import 'admin_ref.dart';

/// Platform admin panel (/admin). Staff-only and English-only: farmers never see it.
/// Each tab is shown only to the platform roles the server allows for it.
class AdminPage extends ConsumerWidget {
  const AdminPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final auth = ref.watch(authControllerProvider);
    final role = auth is AuthSignedIn ? auth.user.platformRole : 'none';
    final ops = role == 'super_admin' || role == 'support';
    final catalog = role == 'super_admin' || role == 'catalog_editor';
    final tabs = <(Tab, Widget)>[
      if (ops) (const Tab(icon: Icon(Icons.agriculture), text: 'Farms'), _FarmsTab(superAdmin: role == 'super_admin')),
      if (catalog) (const Tab(icon: Icon(Icons.inventory_2_outlined), text: 'Catalogue'), const _CatalogTab()),
      if (catalog) (const Tab(icon: Icon(Icons.list_alt), text: 'Lookups'), const _LookupsTab()),
      if (catalog) (const Tab(icon: Icon(Icons.public), text: 'Countries'), const CountriesTab()),
      if (catalog) (const Tab(icon: Icon(Icons.straighten), text: 'Units'), const UnitsTab()),
      if (catalog) (const Tab(icon: Icon(Icons.map_outlined), text: 'Regions'), const RegionsTab()),
      if (ops)
        (
          const Tab(icon: Icon(Icons.workspace_premium_outlined), text: 'Plans'),
          _PlansTab(superAdmin: role == 'super_admin'),
        ),
      if (ops)
        (
          const Tab(icon: Icon(Icons.gavel_outlined), text: 'Legal pages'),
          LegalTab(canEdit: role == 'super_admin'),
        ),
    ];
    if (tabs.isEmpty) return const Scaffold(body: Center(child: Text('Platform staff only')));
    return DefaultTabController(
      length: tabs.length,
      child: Scaffold(
        appBar: AppBar(
          title: const Text('Admin panel'),
          actions: [
            IconButton(
              tooltip: 'Settings',
              icon: const Icon(Icons.settings_outlined),
              onPressed: () => context.go('/settings'),
            ),
          ],
          bottom: TabBar(isScrollable: true, tabs: [for (final t in tabs) t.$1]),
        ),
        body: TabBarView(children: [for (final t in tabs) t.$2]),
      ),
    );
  }
}

Future<void> _guard(BuildContext context, Future<void> Function() action, {String? done}) async {
  final messenger = ScaffoldMessenger.of(context);
  try {
    await action();
    if (done != null) messenger.showSnackBar(SnackBar(content: Text(done)));
  } catch (e) {
    messenger.showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
  }
}

class _SearchField extends StatefulWidget {
  const _SearchField({required this.onChanged});
  final ValueChanged<String> onChanged;
  @override
  State<_SearchField> createState() => _SearchFieldState();
}

class _SearchFieldState extends State<_SearchField> {
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.all(Tokens.sm),
    child: TextField(
      decoration: const InputDecoration(prefixIcon: Icon(Icons.search), hintText: 'Search'),
      onSubmitted: widget.onChanged,
    ),
  );
}

// ============================================================ Farms

class _FarmsTab extends ConsumerWidget {
  const _FarmsTab({required this.superAdmin});
  final bool superAdmin;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final s = ref.watch(adminOrgsProvider);
    final n = ref.read(adminOrgsProvider.notifier);
    final plans = ref.watch(plansProvider).value ?? const <Plan>[];
    String planName(String? id) => plans.where((p) => p.id == id).firstOrNull?.name ?? '—';
    return Scaffold(
      floatingActionButton: FloatingActionButton.extended(heroTag: null, 
        onPressed: () => _enrol(context, ref),
        icon: const Icon(Icons.add),
        label: const Text('Enrol farm'),
      ),
      body: Column(
        children: [
          DemoCard(canReset: superAdmin),
          _SearchField(onChanged: (q) => n.setQuery(s.query.copyWith(q: q))),
          Expanded(
            child: PagedListView<AdminOrg>(
              state: s,
              onRefresh: n.refresh,
              onLoadMore: n.loadMore,
              empty: const EmptyState(icon: Icons.agriculture, title: 'No farms yet'),
              itemBuilder: (context, o) => ListTile(
                title: Text('${o.name}  ·  ${o.code}'),
                subtitle: Text(
                  '${planName(o.planId)} · ${o.members} members · ${o.status}'
                  '${o.planExpiresAt == null ? '' : ' · expires ${o.planExpiresAt!.toLocal().toString().substring(0, 10)}'}',
                ),
                trailing: const Icon(Icons.chevron_right),
                onTap: () => showModalBottomSheet<void>(
                  context: context,
                  isScrollControlled: true,
                  builder: (_) => _FarmSheet(org: o, plans: plans, superAdmin: superAdmin),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _enrol(BuildContext context, WidgetRef ref) async {
    final repo = ref.read(adminRepositoryProvider);
    final states = await repo.states();
    if (!context.mounted) return;
    final code = TextEditingController(),
        name = TextEditingController(),
        owner = TextEditingController(),
        login = TextEditingController();
    String? state;
    var adult = false;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, set) => AlertDialog(
          title: const Text('Enrol a farm'),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                TextField(
                  controller: code,
                  decoration: const InputDecoration(labelText: 'Farm code (username prefix)'),
                ),
                TextField(
                  controller: name,
                  decoration: const InputDecoration(labelText: 'Farm name'),
                ),
                // 36 states/UTs: type to filter instead of scrolling a long menu.
                DropdownMenu<String>(
                  label: const Text('State'),
                  expandedInsets: EdgeInsets.zero,
                  enableFilter: true,
                  requestFocusOnTap: true,
                  menuHeight: 300,
                  dropdownMenuEntries: [
                    for (final r in states) DropdownMenuEntry(value: r['id'] as String, label: r['name'] as String),
                  ],
                  onSelected: (v) => state = v,
                ),
                TextField(
                  controller: owner,
                  decoration: const InputDecoration(labelText: 'Owner name'),
                ),
                TextField(
                  controller: login,
                  decoration: const InputDecoration(labelText: 'Owner login (after the dot)'),
                ),
                CheckboxListTile(
                  value: adult,
                  onChanged: (v) => set(() => adult = v ?? false),
                  title: const Text('The owner is 18 or older'),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('Cancel')),
            FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('Enrol')),
          ],
        ),
      ),
    );
    if (ok != true || !context.mounted) return;
    await _guard(context, () async {
      final out = await repo.enrol({
        'code': code.text,
        'name': name.text,
        'country_code': 'IN',
        'region_id': state,
        'owner': {'name': owner.text, 'login': login.text},
        'age_confirmed': adult,
      });
      await ref.read(adminOrgsProvider.notifier).refresh();
      final o = (out['owner'] as Map).cast<String, dynamic>();
      if (context.mounted) await _showSecret(context, o['username'] as String, o['temporary_password'] as String);
    });
  }
}

Future<void> _showSecret(BuildContext context, String username, String password) => showDialog<void>(
  context: context,
  builder: (ctx) => AlertDialog(
    title: const Text('Temporary password'),
    scrollable: true,
    content: SelectableText(
      'Username: $username\nPassword: $password\n\n'
      'Share it privately. It is shown only once and must be changed at first sign-in.',
    ),
    actions: [
      TextButton(
        onPressed: () => Clipboard.setData(ClipboardData(text: password)),
        child: const Text('Copy password'),
      ),
      FilledButton(onPressed: () => Navigator.pop(ctx), child: const Text('Done')),
    ],
  ),
);

class _FarmSheet extends ConsumerWidget {
  const _FarmSheet({required this.org, required this.plans, required this.superAdmin});
  final AdminOrg org;
  final List<Plan> plans;
  final bool superAdmin;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final n = ref.read(adminOrgsProvider.notifier);
    // scrolls: on small phones / large text the plan, expiry, status and owner controls are taller than the screen
    return SafeArea(
      child: SingleChildScrollView(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(org.name, style: Theme.of(context).textTheme.titleLarge),
            Text('Code ${org.code} · ${org.members} members'),
            const SizedBox(height: Tokens.md),
            if (superAdmin) ...[
              DropdownButtonFormField<String>(
                isExpanded: true,
                initialValue: org.planId,
                decoration: const InputDecoration(labelText: 'Plan'),
                items: [
                  for (final p in plans.where((p) => p.active || p.id == org.planId))
                    DropdownMenuItem(value: p.id, child: Text(p.name, overflow: TextOverflow.ellipsis)),
                ],
                onChanged: (v) => _guard(context, () => n.update(org, {'plan_id': v}), done: 'Plan changed'),
              ),
              const SizedBox(height: Tokens.sm),
              OutlinedButton.icon(
                icon: const Icon(Icons.event),
                label: Text(
                  org.planExpiresAt == null
                      ? 'Set plan expiry'
                      : 'Plan expires ${org.planExpiresAt!.toLocal().toString().substring(0, 10)}',
                ),
                onPressed: () async {
                  final d = await showDatePicker(
                    context: context,
                    firstDate: DateTime.now(),
                    lastDate: DateTime.now().add(const Duration(days: 3650)),
                    initialDate: org.planExpiresAt ?? DateTime.now().add(const Duration(days: 365)),
                  );
                  if (d != null && context.mounted) {
                    await _guard(
                      context,
                      () => n.update(org, {'plan_expires_at': d.toUtc().toIso8601String()}),
                      done: 'Expiry set',
                    );
                  }
                },
              ),
              const SizedBox(height: Tokens.sm),
              SegmentedButton<String>(
                segments: const [
                  ButtonSegment(value: 'active', label: Text('Active')),
                  ButtonSegment(value: 'suspended', label: Text('Suspended')),
                ],
                selected: {org.status == 'closed' ? 'suspended' : org.status},
                onSelectionChanged: (s) =>
                    _guard(context, () => n.update(org, {'status': s.first}), done: 'Status changed'),
              ),
            ],
            const SizedBox(height: Tokens.md),
            Text('Owners', style: Theme.of(context).textTheme.titleMedium),
            FutureBuilder(
              future: ref.read(adminRepositoryProvider).owners(org.id),
              builder: (context, snap) => Column(
                children: [
                  if (!snap.hasData) const LinearProgressIndicator(),
                  for (final o in snap.data ?? const <Map<String, dynamic>>[])
                    ListTile(
                      title: Text(o['name'] as String),
                      subtitle: Text(o['username'] as String),
                      // icon + tooltip: a text button filled the whole row on small phones with large text
                      trailing: IconButton(
                        tooltip: 'Reset password',
                        icon: const Icon(Icons.lock_reset),
                        onPressed: () => _guard(context, () async {
                          final pw = await ref
                              .read(adminRepositoryProvider)
                              .resetOwnerPassword(org.id, o['id'] as String);
                          if (context.mounted) await _showSecret(context, o['username'] as String, pw);
                        }),
                      ),
                    ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

// ============================================================ Catalogue

const _statuses = ['pending', 'approved', 'private', 'rejected', 'merged', ''];

class _CatalogTab extends ConsumerWidget {
  const _CatalogTab();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final s = ref.watch(adminCatalogProvider);
    final n = ref.read(adminCatalogProvider.notifier);
    final status = s.query.filters['status'] ?? '';
    return Column(
      children: [
        _SearchField(onChanged: (q) => n.setQuery(s.query.copyWith(q: q))),
        SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          padding: const EdgeInsets.symmetric(horizontal: Tokens.sm),
          child: Row(
            children: [
              for (final st in _statuses)
                Padding(
                  padding: const EdgeInsets.only(right: Tokens.xs),
                  child: ChoiceChip(
                    label: Text(st.isEmpty ? 'All' : st),
                    selected: status == st,
                    onSelected: (_) => n.setQuery(s.query.copyWith(filters: {...s.query.filters, 'status': st})),
                  ),
                ),
            ],
          ),
        ),
        Expanded(
          child: PagedListView<CatalogItem>(
            state: s,
            onRefresh: n.refresh,
            onLoadMore: n.loadMore,
            empty: const EmptyState(icon: Icons.inventory_2_outlined, title: 'Nothing here'),
            itemBuilder: (context, x) => ListTile(
              title: Text(x.brand.isEmpty ? x.name : '${x.name} · ${x.brand}'),
              subtitle: Text(
                '${x.kind} · ${x.status} · registration: ${x.regStatus}${x.fromFarm ? ' · added by a farm' : ''}'
                '${x.attrs.isEmpty ? '' : '\n${x.attrs.entries.map((e) => '${e.key}: ${e.value}').join(', ')}'}',
              ),
              isThreeLine: x.attrs.isNotEmpty,
              trailing: x.status == 'merged' ? null : _CatalogActions(item: x),
            ),
          ),
        ),
      ],
    );
  }
}

class _CatalogActions extends ConsumerWidget {
  const _CatalogActions({required this.item});
  final CatalogItem item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final n = ref.read(adminCatalogProvider.notifier);
    final reviewable = item.status == 'pending' || item.status == 'private' || item.status == 'rejected';
    return PopupMenuButton<String>(
      tooltip: 'Actions',
      onSelected: (a) async {
        switch (a) {
          case 'approve':
            await _guard(context, () => n.review(item, 'approve'), done: 'Approved');
          case 'reject':
            final note = await _prompt(context, 'Reason for rejecting');
            if (note != null && context.mounted) {
              await _guard(context, () => n.review(item, 'reject', note: note), done: 'Rejected');
            }
          case 'edit':
            final body = await catalogItemForm(context, ref, item);
            if (body != null && body.isNotEmpty && context.mounted) {
              await _guard(context, () async {
                await ref.read(adminRepositoryProvider).updateItem(item, body);
                await n.refresh();
              }, done: 'Saved');
            }
          case 'merge':
            final target = await showDialog<CatalogItem>(
              context: context,
              builder: (_) => _MergePicker(item: item),
            );
            if (target != null && context.mounted) {
              await _guard(context, () => n.merge(item, target.id), done: 'Merged into ${target.name}');
            }
          case final reg:
            await _guard(context, () async {
              await ref.read(adminRepositoryProvider).updateItem(item, {'reg_status': reg});
              await n.refresh();
            }, done: 'Registration status: $reg');
        }
      },
      itemBuilder: (_) => [
        if (reviewable) const PopupMenuItem(value: 'approve', child: Text('Approve')),
        if (item.status == 'pending' || item.status == 'private')
          const PopupMenuItem(value: 'reject', child: Text('Reject')),
        const PopupMenuItem(value: 'edit', child: Text('Edit…')),
        const PopupMenuItem(value: 'merge', child: Text('Merge into…')),
        const PopupMenuDivider(),
        for (final r in ['registered', 'restricted', 'banned', 'unknown'])
          if (r != item.regStatus) PopupMenuItem(value: r, child: Text('Mark $r')),
      ],
    );
  }
}

/// Search approved items of the same kind to merge a duplicate into.
class _MergePicker extends ConsumerStatefulWidget {
  const _MergePicker({required this.item});
  final CatalogItem item;
  @override
  ConsumerState<_MergePicker> createState() => _MergePickerState();
}

class _MergePickerState extends ConsumerState<_MergePicker> {
  List<CatalogItem> _results = const [];

  Future<void> _search(String q) async {
    final page = await ref
        .read(adminRepositoryProvider)
        .catalog(
          ListQuery(q: q, filters: {'status': 'approved', 'kind': widget.item.kind}, sort: 'name', limit: 20),
          null,
        );
    if (mounted) setState(() => _results = page.items.where((x) => x.id != widget.item.id).toList());
  }

  @override
  void initState() {
    super.initState();
    _search(widget.item.name.split(' ').first);
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text('Merge "${widget.item.name}" into', maxLines: 2, overflow: TextOverflow.ellipsis),
    // the dialog scrolls: on a 320 px-tall phone with large text even a third of the screen is less than the field
    scrollable: true,
    content: SizedBox(
      width: 420,
      // a third of the screen, 200..360 px (search field + a few results); the dialog scrolls when that is too tall
      height: (MediaQuery.sizeOf(context).height * 0.33).clamp(200, 360),
      child: Column(
        children: [
          TextField(
            decoration: const InputDecoration(prefixIcon: Icon(Icons.search)),
            onSubmitted: _search,
          ),
          Expanded(
            child: ListView(
              children: [
                for (final x in _results)
                  ListTile(title: Text(x.name), subtitle: Text(x.brand), onTap: () => Navigator.pop(context, x)),
              ],
            ),
          ),
        ],
      ),
    ),
    actions: [TextButton(onPressed: () => Navigator.pop(context), child: const Text('Cancel'))],
  );
}

Future<String?> _prompt(BuildContext context, String title, {String initial = ''}) {
  final c = TextEditingController(text: initial);
  return showDialog<String>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(title),
      content: TextField(controller: c, autofocus: true),
      actions: [
        TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('Cancel')),
        FilledButton(onPressed: () => Navigator.pop(ctx, c.text.trim()), child: const Text('OK')),
      ],
    ),
  );
}

// ============================================================ Lookups

class _LookupsTab extends ConsumerStatefulWidget {
  const _LookupsTab();
  @override
  ConsumerState<_LookupsTab> createState() => _LookupsTabState();
}

class _LookupsTabState extends ConsumerState<_LookupsTab> {
  String? _key;
  String _filter = '';

  @override
  Widget build(BuildContext context) {
    final lists = ref.watch(lookupListsProvider);
    return lists.when(
      loading: () => const Center(child: CircularProgressIndicator()),
      error: (e, _) => Center(child: Text(ApiException.from(e).message)),
      data: (ls) {
        String name(Map<String, dynamic> l) => (l['names'] as Map)['en'] as String? ?? l['key'] as String;
        final shown = ls.where((l) => name(l).toLowerCase().contains(_filter.toLowerCase())).toList();
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            // ~60 lists in the full spec: filter box + chips (every list one tap away).
            Padding(
              padding: const EdgeInsets.fromLTRB(Tokens.sm, Tokens.sm, Tokens.sm, 0),
              child: TextField(
                decoration: const InputDecoration(prefixIcon: Icon(Icons.filter_list), hintText: 'Filter lists'),
                onChanged: (v) => setState(() => _filter = v.trim()),
              ),
            ),
            // One scrolling row: with 25+ lists a wrapped block filled a phone screen and hid the values.
            SingleChildScrollView(
              key: const Key('lookup-lists'),
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.all(Tokens.sm),
              child: Row(
                children: [
                  for (final l in shown)
                    Padding(
                      padding: const EdgeInsets.only(right: Tokens.xs),
                      child: ChoiceChip(
                        label: Text(name(l)),
                        selected: _key == l['key'],
                        onSelected: (_) => setState(() => _key = l['key'] as String),
                      ),
                    ),
                ],
              ),
            ),
            const Divider(height: 1),
            if (_key != null)
              Expanded(child: _LookupValues(listKey: _key!))
            else
              const Expanded(child: Center(child: Text('Choose a list to see and edit its values'))),
          ],
        );
      },
    );
  }
}

class _LookupValues extends ConsumerWidget {
  const _LookupValues({required this.listKey});
  final String listKey;

  Future<Map<String, String>?> _labels(BuildContext context, {LookupValue? v, bool withCode = false}) async {
    final code = TextEditingController(),
        en = TextEditingController(text: v?.labels['en']),
        hi = TextEditingController(text: v?.labels['hi']);
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(v == null ? 'Add value' : 'Rename "${v.code}"'),
        scrollable: true, // landscape phones: three fields + actions are taller than 360 px
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (withCode)
              TextField(
                controller: code,
                decoration: const InputDecoration(labelText: 'Code (never changes)'),
              ),
            TextField(
              controller: en,
              decoration: const InputDecoration(labelText: 'English label'),
            ),
            TextField(
              controller: hi,
              decoration: const InputDecoration(labelText: 'Hindi label'),
            ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('Cancel')),
          FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('Save')),
        ],
      ),
    );
    if (ok != true) return null;
    return {
      if (withCode) '_code': code.text.trim(),
      'en': en.text.trim(),
      if (hi.text.trim().isNotEmpty) 'hi': hi.text.trim(),
    };
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final values = ref.watch(lookupValuesProvider(listKey));
    final n = ref.read(lookupValuesProvider(listKey).notifier);
    return Scaffold(
      floatingActionButton: FloatingActionButton(heroTag: null, 
        tooltip: 'Add value',
        onPressed: () async {
          final l = await _labels(context, withCode: true);
          if (l == null || !context.mounted) return;
          final code = l.remove('_code')!;
          await _guard(context, () => n.add(code, l));
        },
        child: const Icon(Icons.add),
      ),
      body: values.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => Center(child: Text(ApiException.from(e).message)),
        data: (vs) {
          String labelOf(String id) => vs.where((x) => x.id == id).firstOrNull?.label('en') ?? id;
          return ListView(
            padding: const EdgeInsets.only(bottom: 96),
            children: [
              // room so the add button never covers the last row
              for (final v in vs)
                ListTile(
                  title: Text('${v.label('en')}${v.labels['hi'] == null ? '' : '  ·  ${v.labels['hi']}'}'),
                  subtitle: Text(
                    v.mergedInto != null
                        ? '${v.code} · merged into ${labelOf(v.mergedInto!)}'
                        : '${v.code}${v.active ? '' : ' · inactive'}',
                  ),
                  enabled: v.mergedInto == null,
                  trailing: v.mergedInto != null
                      ? null
                      : PopupMenuButton<String>(
                          onSelected: (a) async {
                            switch (a) {
                              case 'rename':
                                final l = await _labels(context, v: v);
                                if (l != null && context.mounted) {
                                  await _guard(context, () => n.rename(v, l), done: 'Renamed everywhere');
                                }
                              case 'toggle':
                                await _guard(context, () => n.setActive(v, !v.active));
                              case 'merge':
                                final into = await showDialog<LookupValue>(
                                  context: context,
                                  builder: (ctx) => SimpleDialog(
                                    title: Text('Merge "${v.label('en')}" into'),
                                    children: [
                                      for (final t in vs.where((t) => t.id != v.id && t.mergedInto == null))
                                        SimpleDialogOption(
                                          onPressed: () => Navigator.pop(ctx, t),
                                          child: Text(t.label('en')),
                                        ),
                                    ],
                                  ),
                                );
                                if (into != null && context.mounted) {
                                  await _guard(context, () => n.merge(v, into.id), done: 'Merged');
                                }
                            }
                          },
                          itemBuilder: (_) => [
                            const PopupMenuItem(value: 'rename', child: Text('Rename')),
                            PopupMenuItem(value: 'toggle', child: Text(v.active ? 'Deactivate' : 'Activate')),
                            const PopupMenuItem(value: 'edit', child: Text('Edit…')),
        const PopupMenuItem(value: 'merge', child: Text('Merge into…')),
                          ],
                        ),
                ),
            ],
          );
        },
      ),
    );
  }
}

// ============================================================ Plans

class _PlansTab extends ConsumerWidget {
  const _PlansTab({required this.superAdmin});
  final bool superAdmin;

  String _lim(num? v, [String unit = '']) => v == null ? 'unlimited' : '$v$unit';

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final plans = ref.watch(plansProvider);
    final list = plans.when(
      loading: () => const Center(child: CircularProgressIndicator()),
      error: (e, _) => Center(child: Text(ApiException.from(e).message)),
      data: (ps) => ListView(
        children: [
          for (final p in ps)
            ListTile(
              title: Text('${p.name}${p.active ? '' : ' (inactive)'}'),
              subtitle: Text(
                'Members ${_lim(p.maxMembers)} · Area ${planAreaLabel(p.maxAreaM2)}'
                ' · Plants ${_lim(p.maxPlants)} · Storage ${_lim(p.storageMb, ' MB')}'
                ' · Sensors ${_lim(p.json['max_sensors'] as num?)} · ${p.orgs} farms',
              ),
              trailing: superAdmin
                  ? IconButton(
                      key: Key('plan-edit-${p.code}'),
                      tooltip: 'Edit plan',
                      icon: const Icon(Icons.edit_outlined),
                      onPressed: () async {
                        final body = await planForm(context, p);
                        if (body == null || !context.mounted) return;
                        await _guard(context, () => ref.read(plansProvider.notifier).save(p, body), done: 'Saved');
                      },
                    )
                  : null,
            ),
        ],
      ),
    );
    return Scaffold(
      floatingActionButton: superAdmin
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('plan-new'),
              onPressed: () async {
                final body = await planForm(context, null);
                if (body == null || !context.mounted) return;
                await _guard(context, () => ref.read(plansProvider.notifier).save(null, body), done: 'Plan created');
              },
              icon: const Icon(Icons.add),
              label: const Text('New plan'),
            )
          : null,
      body: list,
    );
  }
}
