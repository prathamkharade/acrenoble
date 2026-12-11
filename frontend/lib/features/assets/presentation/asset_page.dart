import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/mini_chart.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import 'asset_specs.dart';
import 'bills.dart';

final _assetProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(entityApiProvider).get('/v1/assets/$id'),
);

/// A machine (TODO 27): details and valuation (straight-line book value), edit/delete, maintenance plans
/// (add, edit, mark done) and its breakdowns (report, fix). Online only.
class AssetPage extends ConsumerWidget {
  const AssetPage({super.key, required this.assetId});
  final String assetId;

  String get _breakdowns => '/v1/breakdowns?filter[asset_id]=$assetId';

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final sp = AssetSpecs(ref, l, Localizations.localeOf(context).languageCode);
    final a = ref.watch(_assetProvider(assetId));
    final money = ref.watch(seeMoneyProvider);
    final canEdit = ref.watch(canProvider('assets.edit'));
    final canCreate = ref.watch(canProvider('assets.create'));
    Future<void> reload() async {
      ref.invalidate(_assetProvider(assetId));
      await ref.read(entityListProvider(_breakdowns).notifier).refresh();
    }

    return Scaffold(
      appBar: AppBar(
        title: Text(a.value?['name'] as String? ?? l.machine, overflow: TextOverflow.ellipsis),
        actions: [
          if (canEdit && a.hasValue)
            IconButton(
              key: const Key('asset-edit'),
              tooltip: l.edit,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final ok = await editEntity(
                  context,
                  ref,
                  base: '/v1/assets',
                  title: l.edit,
                  row: ApiRow(a.value!),
                  fields: sp.asset(),
                  canDelete: ref.read(canProvider('assets.delete')),
                  keyPrefix: 'asset',
                  offline: true,
                );
                if (!ok || !context.mounted) return;
                try {
                  await ref.read(entityApiProvider).get('/v1/assets/$assetId');
                  ref.invalidate(_assetProvider(assetId));
                } catch (e) {
                  if (ApiException.from(e).status == 404 && context.mounted) {
                    Navigator.of(context).maybePop(); // deleted
                  }
                }
              },
            ),
        ],
      ),
      floatingActionButton: canCreate
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('breakdown-add'),
              onPressed: () async {
                if (await editEntity(
                  context,
                  ref,
                  base: '/v1/breakdowns',
                  title: l.reportBreakdown,
                  fields: sp.breakdown(),
                  fixed: {'asset_id': assetId, 'create_task': true},
                  keyPrefix: 'breakdown',
                  offline: true,
                )) {
                  await reload();
                }
              },
              icon: const Icon(Icons.car_repair_outlined),
              label: Text(l.reportBreakdown),
            )
          : null,
      body: a.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
        data: (x) {
          final plans = (x['plans'] as List? ?? const []).cast<Map<String, dynamic>>();
          String n(Object? v) => MiniChart.fmt(v as num?);
          return EntityList(
            path: _breakdowns,
            header: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(Tokens.md),
                    child: Wrap(
                      spacing: Tokens.lg,
                      runSpacing: Tokens.sm,
                      children: [
                        _Fact(l.statusLabel, sp.statusLabel(x['status'] as String? ?? 'active')),
                        _Fact(l.hourMeter, n(x['hour_meter'])),
                        if ((x['serial'] as String? ?? '').isNotEmpty) _Fact(l.serialNo, x['serial'] as String),
                        if ((x['registration_no'] as String? ?? '').isNotEmpty)
                          _Fact(l.registrationNo, x['registration_no'] as String),
                        if (x['purchase_on'] != null) _Fact(l.purchasedOn, '${x['purchase_on']}'),
                        if (money && x['cost'] != null) _Fact(l.costLabel, n(x['cost'])),
                        if (money && x['book_value'] != null) _Fact(l.bookValue, n(x['book_value']), id: 'asset-book'),
                        if (money && x['depreciation_per_year'] != null)
                          _Fact(l.depreciationYear, n(x['depreciation_per_year'])),
                        if (x['warranty_until'] != null) _Fact(l.warrantyUntil, '${x['warranty_until']}'),
                        if (x['insurance_until'] != null) _Fact(l.insuranceUntil, '${x['insurance_until']}'),
                      ],
                    ),
                  ),
                ),
                SolarCard(assetId),
                ListTile(
                  title: Text(l.maintenancePlans, style: Theme.of(context).textTheme.titleSmall),
                  trailing: canCreate
                      ? IconButton(
                          key: const Key('plan-add'),
                          tooltip: l.addPlan,
                          icon: const Icon(Icons.add),
                          onPressed: () async {
                            if (await editEntity(
                              context,
                              ref,
                              base: '/v1/maintenance-plans',
                              title: l.addPlan,
                              fields: sp.plan(),
                              fixed: {'asset_id': assetId},
                              keyPrefix: 'plan',
                              offline: true,
                            )) {
                              await reload();
                            }
                          },
                        )
                      : null,
                ),
                if (plans.isEmpty)
                  Padding(padding: const EdgeInsets.symmetric(horizontal: Tokens.md), child: Text(l.noPlans)),
                for (final p in plans)
                  Card(
                    child: ListTile(
                      key: Key('plan-${p['name']}'),
                      leading: Icon(p['due'] == true ? Icons.build_circle : Icons.build_circle_outlined),
                      title: Text(p['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                      subtitle: Text(
                        [
                          if (p['due'] == true) l.serviceDue,
                          if (p['hours_left'] != null) l.hoursLeft(n(p['hours_left'])),
                          if (p['due_on'] != null) l.dueOn('${p['due_on']}'),
                        ].join(' · '),
                      ),
                      trailing: canEdit
                          ? TextButton(
                              key: Key('plan-done-${p['name']}'),
                              onPressed: () async {
                                try {
                                  final res = await ref
                                      .read(entityApiProvider)
                                      .send('POST', '/v1/maintenance-plans/${p['id']}/done', {
                                        'date': ymd(DateTime.now()),
                                        'hours': x['hour_meter'],
                                      });
                                  if (res == null && context.mounted) showSavedOffline(context);
                                } catch (e) {
                                  if (context.mounted) showError(context, ApiException.from(e).message);
                                }
                                await reload();
                              },
                              child: Text(l.markDone),
                            )
                          : null,
                      onTap: canEdit
                          ? () async {
                              try {
                                final full = await ref.read(entityApiProvider).get('/v1/maintenance-plans/${p['id']}');
                                if (!context.mounted) return;
                                if (await editEntity(
                                  context,
                                  ref,
                                  base: '/v1/maintenance-plans',
                                  title: l.edit,
                                  row: ApiRow(full),
                                  fields: sp.plan(),
                                  canDelete: ref.read(canProvider('assets.delete')),
                                  keyPrefix: 'plan',
                                  offline: true,
                                )) {
                                  await reload();
                                }
                              } catch (e) {
                                if (context.mounted) showError(context, ApiException.from(e).message);
                              }
                            }
                          : null,
                    ),
                  ),
                ListTile(title: Text(l.breakdowns, style: Theme.of(context).textTheme.titleSmall)),
              ],
            ),
            empty: Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(l.noBreakdowns)),
            item: (c, r) => BreakdownTile(r, onChanged: reload),
          );
        },
      ),
    );
  }
}

/// A breakdown: description, severity/status, repair cost; tap to edit (mark fixed).
class BreakdownTile extends ConsumerWidget {
  const BreakdownTile(this.r, {super.key, required this.onChanged});
  final ApiRow r;
  final Future<void> Function() onChanged;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final fixed = r.s('status') == 'fixed';
    return Card(
      child: ListTile(
        key: Key('breakdown-${r.id}'),
        leading: Icon(fixed ? Icons.check_circle_outline : Icons.car_repair_outlined),
        title: Text(
          [if (r.s('asset_name').isNotEmpty) r.s('asset_name'), r.s('description')].where((s) => s.isNotEmpty).join(' · '),
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
        ),
        subtitle: Text(
          [
            r.s('date'),
            fixed ? l.fixedLabel : (r.s('severity') == 'stopped' ? l.machineStopped : l.openLabel),
            if (r.json['repair_cost'] != null) '${l.repairCost}: ${MiniChart.fmt(r.json['repair_cost'] as num)}',
          ].join(' · '),
        ),
        onTap: ref.watch(canProvider('assets.edit'))
            ? () async {
                final sp = AssetSpecs(ref, l, Localizations.localeOf(context).languageCode);
                if (await editEntity(
                  context,
                  ref,
                  base: '/v1/breakdowns',
                  title: l.edit,
                  row: r,
                  fields: sp.breakdown(),
                  canDelete: ref.read(canProvider('assets.delete')),
                  keyPrefix: 'breakdown',
                  offline: true,
                )) {
                  await onChanged();
                }
              }
            : null,
      ),
    );
  }
}

class _Fact extends StatelessWidget {
  const _Fact(this.label, this.value, {this.id});
  final String label, value;
  final String? id;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context).textTheme;
    return ConstrainedBox(
      constraints: const BoxConstraints(minWidth: 96, maxWidth: 220),
      child: Column(
        key: id == null ? null : Key(id!),
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(label, style: t.labelSmall, overflow: TextOverflow.ellipsis),
          Text(value, style: t.titleSmall, overflow: TextOverflow.ellipsis),
        ],
      ),
    );
  }
}
