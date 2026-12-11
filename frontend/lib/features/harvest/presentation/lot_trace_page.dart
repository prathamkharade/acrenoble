import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_client.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../../stock/presentation/trip_labels.dart';
import '../application/harvest_controllers.dart';
import 'harvest_page.dart' show fmtQty, lotStatusLabel, saleStatusLabel;
import 'lot_actions.dart';

/// One lot traced back (places, crop batch, harvest, every chemical application on those places
/// with its PHI, people) and forward (split lots, sales). Inside-PHI applications carry a
/// warning icon and text, never colour alone (RULES §14).
class LotTracePage extends ConsumerWidget {
  const LotTracePage({super.key, required this.lotId, this.code});
  final String lotId;
  final String? code;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final t = ref.watch(traceProvider(lotId));
    return Scaffold(
      appBar: AppBar(
        title: Text(code ?? l.trace),
        actions: [
          if (ref.watch(canProvider('sales.view')))
            IconButton(
              key: const Key('trace-recall'),
              tooltip: l.recall,
              icon: const Icon(Icons.campaign_outlined),
              onPressed: () => context.push(
                '/settings/harvest/recall?lot=$lotId${code == null ? '' : '&code=${Uri.encodeComponent(code!)}'}',
              ),
            ),
          if (ref.watch(canProvider('harvest.edit')) && t.value?['lot'] is Map)
            LotActionsButton(
              lot: (t.value!['lot'] as Map).cast<String, dynamic>(),
              onDone: () {
                ref.invalidate(traceProvider(lotId));
                ref.invalidate(harvestListProvider('/v1/lots'));
              },
            ),
        ],
      ),
      body: t.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => Center(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(ApiException.from(e).message),
              TextButton(onPressed: () => ref.invalidate(traceProvider(lotId)), child: Text(l.retry)),
            ],
          ),
        ),
        data: (d) {
          List<Map<String, dynamic>> list(String k) => ((d[k] as List?) ?? const []).cast<Map<String, dynamic>>();
          final lot = (d['lot'] as Map?)?.cast<String, dynamic>() ?? const {};
          final batch = (d['crop_batch'] as Map?)?.cast<String, dynamic>();
          final chems = list('chemicals');
          final sales = d['sales'] == null ? null : list('sales');
          Widget head(String s) => Padding(
            padding: const EdgeInsets.fromLTRB(16, 16, 16, 4),
            child: Text(s, style: Theme.of(context).textTheme.titleMedium),
          );
          return ContentWidth(
            child: ListView(
              key: const Key('trace-list'),
              padding: const EdgeInsets.only(bottom: 32),
              children: [
                ListTile(
                  leading: const Icon(Icons.inventory_outlined),
                  title: Text('${lot['code'] ?? ''} · ${lot['date'] ?? ''}'),
                  subtitle: Text(
                    [
                      l.lotLeft(
                        fmtQty(lot['qty_left'] as num?),
                        fmtQty(lot['qty'] as num?),
                        (lot['unit'] as String?) ?? 'kg',
                      ),
                      lotStatusLabel(l, (lot['status'] as String?) ?? ''),
                      if (batch != null) '${batch['crop_name'] ?? ''} ${batch['name'] ?? ''}'.trim(),
                    ].join(' · '),
                  ),
                ),
                // M13-B4: a lot that travelled out of its temperature range (icon + words, RULES §14)
                if (lot['cold_excursion'] == true)
                  ListTile(
                    key: const Key('trace-cold-flag'),
                    leading: const Icon(Icons.thermostat),
                    title: Text(l.trip_excursionFlag),
                    trailing: ref.watch(canProvider('harvest.edit'))
                        ? TextButton(
                            key: const Key('trace-cold-clear'),
                            onPressed: () async {
                              try {
                                await ref.read(dioProvider).patch<void>(
                                  '/v1/lots/$lotId',
                                  data: {'cold_excursion': false, 'version': lot['version']},
                                );
                              } catch (e) {
                                if (context.mounted) {
                                  ScaffoldMessenger.of(
                                    context,
                                  ).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
                                }
                              }
                              ref.invalidate(traceProvider(lotId));
                            },
                            child: Text(l.lot_clearExcursion),
                          )
                        : null,
                  ),
                if (list('trips').isNotEmpty && ref.watch(canProvider('trips.view'))) ...[
                  head(l.trips),
                  for (final tr in list('trips'))
                    ListTile(
                      key: Key('trace-trip-${tr['id']}'),
                      dense: true,
                      leading: Icon(tr['cold_excursion'] == true ? Icons.warning_amber_rounded : Icons.local_shipping_outlined),
                      title: Text('${tr['code']} · ${tripStatusText(l, '${tr['status']}')}'),
                      subtitle: Text(
                        [
                          tripTime(tr['planned_at']),
                          for (final e in ((tr['excursions'] as List?) ?? const []).cast<Map<String, dynamic>>())
                            l.trip_excursion(fmtQty(e['peak'] as num?), '${e['minutes']}'),
                        ].join('\n'),
                      ),
                      onTap: () => context.push('/settings/stock/trip/${tr['id']}'),
                    ),
                ],
                head(l.traceSources),
                for (final s in list('sources'))
                  ListTile(
                    dense: true,
                    leading: Icon(s['plant_id'] != null ? Icons.park_outlined : Icons.grid_on_outlined),
                    title: Text((s['label'] as String?) ?? ''),
                    trailing: s['qty'] == null ? null : Text('${fmtQty(s['qty'] as num?)} ${lot['unit'] ?? ''}'),
                  ),
                for (final p in list('parents'))
                  ListTile(
                    dense: true,
                    leading: const Icon(Icons.call_split),
                    title: Text(l.splitFrom(p['code'] as String? ?? '')),
                  ),
                head(l.traceChemicals),
                if (chems.isEmpty) ListTile(dense: true, title: Text(l.noChemicals)),
                for (final c in chems)
                  ListTile(
                    key: Key('trace-chem-${c['activity_id']}'),
                    leading: Icon(c['within_phi'] == true ? Icons.warning_amber_rounded : Icons.science_outlined),
                    title: Text('${c['product'] ?? ''} · ${c['sprayed_on'] ?? ''}'),
                    subtitle: Text(
                      [
                        (c['place'] as String?) ?? '',
                        if (c['phi_days'] != null) 'PHI ${fmtQty(c['phi_days'] as num?)} d → ${c['safe_from'] ?? ''}',
                        if (c['within_phi'] == true) l.withinPhi,
                        if (c['applicator'] != null) c['applicator'] as String,
                      ].join(' · '),
                    ),
                  ),
                head(l.tracePeople),
                for (final p in list('people'))
                  ListTile(
                    dense: true,
                    leading: const Icon(Icons.person_outline),
                    title: Text((p['name'] as String?) ?? ''),
                    subtitle: Text(
                      ((p['roles'] as List?) ?? const [])
                          .map(
                            (r) => switch (r) {
                              'harvested' => l.roleHarvested,
                              'applied_chemical' => l.roleAppliedChemical,
                              'recorded_lot' => l.roleRecordedLot,
                              _ => '$r',
                            },
                          )
                          .join(', '),
                    ),
                  ),
                for (final c in list('children'))
                  ListTile(
                    dense: true,
                    leading: const Icon(Icons.call_split),
                    title: Text('${c['code']}'),
                    subtitle: Text(
                      l.lotLeft(fmtQty(c['qty_left'] as num?), fmtQty(c['qty'] as num?), (c['unit'] as String?) ?? ''),
                    ),
                  ),
                if (sales != null) ...[
                  head(l.sales),
                  if (sales.isEmpty) ListTile(dense: true, title: Text(l.noSales)),
                  for (final s in sales)
                    ListTile(
                      dense: true,
                      leading: const Icon(Icons.point_of_sale),
                      title: Text((s['party_name'] as String?) ?? l.walkIn),
                      subtitle: Text(
                        '${s['date'] ?? ''} · ${s['lot_code'] ?? ''} · ${fmtQty(s['qty'] as num?)} ${s['unit'] ?? ''} · ${saleStatusLabel(l, (s['status'] as String?) ?? '')}',
                      ),
                    ),
                ],
              ],
            ),
          );
        },
      ),
    );
  }
}
