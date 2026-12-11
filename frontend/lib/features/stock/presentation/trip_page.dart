import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../../../shared/widgets/photo_strip.dart';
import '../../ledger/presentation/books_widgets.dart' show rowsOf;
import '../data/trips_repository.dart';
import 'stock_forms.dart' show parseNum, showStockError;
import 'trip_labels.dart';

String _n(Object? v) {
  if (v is! num) return '—';
  return v == v.roundToDouble() ? '${v.toInt()}' : v.toStringAsFixed(1);
}

/// Stock → Trips → one trip (M13-B4): route, vehicle, driver; cold chain (range, readings, excursions, gaps, add a
/// reading); loads (add a lot, remove); delivery proof (who received it, condition, photos); actions depart /
/// deliver / cancel / edit / delete by status. Depart, deliver and readings work offline (Outbox).
class TripPage extends ConsumerStatefulWidget {
  const TripPage({super.key, required this.tripId});
  final String tripId;

  @override
  ConsumerState<TripPage> createState() => _TripPageState();
}

class _TripPageState extends ConsumerState<TripPage> {
  Json? _t;
  bool _busy = false;

  TripsRepository get _repo => ref.read(tripsRepositoryProvider);

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final t = await _repo.get(widget.tripId);
      if (mounted) setState(() => _t = t);
    } catch (e) {
      if (mounted) showStockError(context, e);
    }
  }

  /// Runs a write; a returned trip replaces the page, null (queued offline) shows "saved offline".
  Future<void> _run(Future<Json?> Function() f) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      final t = await f();
      if (!mounted) return;
      if (t == null) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(AppLocalizations.of(context).savedOffline)));
      } else {
        setState(() => _t = t);
      }
    } catch (e) {
      if (mounted) showStockError(context, e);
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// A small form dialog; returns the typed texts by key (null when cancelled). The dialog owns its controllers,
  /// so they live until its closing animation ends.
  Future<Map<String, String>?> _ask(
    String title,
    List<(String, String, bool)> fields, {
    Widget Function(StateSetter set)? extra,
  }) => showDialog<Map<String, String>>(
    context: context,
    builder: (dc) => _AskDialog(title: title, fields: fields, extra: extra),
  );

  Future<void> _depart() async {
    final l = AppLocalizations.of(context);
    final cs = await _ask(l.trip_depart, [('odo', l.trip_odoStart, true)]);
    if (cs == null) return;
    final odo = parseNum(cs['odo']!);
    await _run(() => _repo.depart(widget.tripId, {'odo_start': ?odo, 'at': DateTime.now().toUtc().toIso8601String()}));
  }

  Future<void> _deliver() async {
    final l = AppLocalizations.of(context);
    final seeMoney = ref.read(seeMoneyProvider);
    var cond = 'good';
    final cs = await _ask(
      l.trip_deliver,
      [
        ('by', l.trip_receivedBy, false),
        ('odo', l.trip_odoEnd, true),
        ('fuel', l.trip_fuel, true),
        if (seeMoney) ('freight', l.freight, true),
      ],
      extra: (set) => DropdownButtonFormField<String>(
        key: const Key('trip-ask-condition'),
        initialValue: cond,
        isExpanded: true,
        decoration: InputDecoration(labelText: l.trip_condition),
        items: [
          for (final c in const ['good', 'damaged', 'partial', 'rejected'])
            DropdownMenuItem(
              value: c,
              child: Text(tripConditionLabel(l, c), overflow: TextOverflow.ellipsis),
            ),
        ],
        onChanged: (v) => set(() => cond = v ?? cond),
      ),
    );
    if (cs == null) return;
    final body = <String, dynamic>{
      'at': DateTime.now().toUtc().toIso8601String(),
      'received_by': cs['by']!.trim(),
      'condition': cond,
      'odo_end': ?parseNum(cs['odo']!),
      'fuel_l': ?parseNum(cs['fuel']!),
      if (seeMoney) 'freight': ?parseNum(cs['freight']!),
    };
    await _run(() => _repo.deliver(widget.tripId, body));
  }

  Future<void> _reading() async {
    final l = AppLocalizations.of(context);
    final cs = await _ask(l.trip_addReading, [('v', l.trip_tempC, true)]);
    if (cs == null) return;
    final v = parseNum(cs['v']!);
    if (v == null) return;
    await _run(() => _repo.addReading(widget.tripId, v));
  }

  /// Places a logger device on this trip (its cargo meters follow; a trip it leaves keeps its readings).
  Future<void> _attachLogger() async {
    final l = AppLocalizations.of(context);
    List<Json> devices;
    try {
      devices = await _repo.options('/v1/devices', {'sort': 'name'});
    } catch (e) {
      if (mounted) showStockError(context, e);
      return;
    }
    if (!mounted) return;
    final pick = await showDialog<Json>(
      context: context,
      builder: (dc) => SimpleDialog(
        title: Text(l.trip_attachLogger),
        children: [
          for (final d in devices)
            SimpleDialogOption(
              key: Key('trip-device-${d['id']}'),
              onPressed: () => Navigator.of(dc).pop(d),
              child: Text('${d['name']}'),
            ),
          if (devices.isEmpty) Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(l.trip_noDevices)),
        ],
      ),
    );
    if (pick == null) return;
    await _run(() async {
      await _repo.placeDevice('${pick['id']}', widget.tripId, (pick['version'] as num?)?.toInt() ?? 1);
      return _repo.get(widget.tripId);
    });
  }

  Future<void> _addLoad() async {
    final l = AppLocalizations.of(context);
    List<Json> lots;
    try {
      lots = await _repo.options('/v1/lots', {'sort': '-date'});
    } catch (e) {
      if (mounted) showStockError(context, e);
      return;
    }
    if (!mounted) return;
    final taken = {for (final x in rowsOf(_t?['loads'])) x['lot_id']};
    final pick = await showDialog<Json>(
      context: context,
      builder: (dc) => SimpleDialog(
        title: Text(l.trip_addLoad),
        children: [
          for (final x in lots.where((x) => !taken.contains(x['id']) && (x['qty_left'] as num? ?? 0) > 0))
            SimpleDialogOption(
              key: Key('trip-lot-${x['id']}'),
              onPressed: () => Navigator.of(dc).pop(x),
              child: Text(
                '${x['code']} · ${_n(x['qty_left'])} ${x['unit'] ?? ''}'
                '${x['crop_name'] == null ? '' : ' · ${x['crop_name']}'}',
              ),
            ),
          if (lots.isEmpty) Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(l.trip_noLots)),
        ],
      ),
    );
    if (pick == null) return;
    await _run(() => _repo.addLoad(widget.tripId, {'ref_type': 'lot', 'ref_id': pick['id']}));
  }

  Future<void> _confirm(String text, Future<void> Function() f) async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        content: Text(text),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.no)),
          FilledButton(key: const Key('trip-confirm'), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.ok)),
        ],
      ),
    );
    if (ok == true) await f();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = _t;
    final canEdit = ref.watch(canProvider('trips.edit'));
    final seeMoney = ref.watch(seeMoneyProvider);
    if (t == null) {
      return Scaffold(
        appBar: AppBar(),
        body: const Center(child: CircularProgressIndicator()),
      );
    }
    final status = '${t['status']}';
    final open = status == 'planned' || status == 'en_route';
    final loads = rowsOf(t['loads']);
    final ex = rowsOf(t['excursions']);
    final gaps = rowsOf(t['gaps']);
    final rd = (t['readings'] as Map?)?.cast<String, dynamic>() ?? const {};
    final meters = rowsOf(t['meters']);
    final hasRange = t['temp_min'] != null || t['temp_max'] != null;
    final theme = Theme.of(context);
    Widget head(String s, [Widget? trailing]) => ListTile(
      title: Text(s, style: theme.textTheme.titleMedium),
      trailing: trailing,
    );
    return Scaffold(
      appBar: AppBar(
        title: Text('${t['code']}'),
        actions: [
          if (canEdit && status != 'cancelled' && t['_offline'] != true)
            IconButton(
              key: const Key('trip-edit'),
              tooltip: l.edit,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final id = await context.push<String>('/settings/stock/trip-form?id=${widget.tripId}');
                if (id != null) await _load();
              },
            ),
          if (ref.watch(canProvider('trips.delete')) && (status == 'planned' || status == 'cancelled'))
            IconButton(
              key: const Key('trip-delete'),
              tooltip: l.delete,
              icon: const Icon(Icons.delete_outline),
              onPressed: () => _confirm(l.trip_deleteQ, () async {
                try {
                  await _repo.delete(widget.tripId);
                  if (context.mounted) Navigator.of(context).pop();
                } catch (e) {
                  if (context.mounted) showStockError(context, e);
                }
              }),
            ),
        ],
      ),
      body: RefreshIndicator(
        onRefresh: _load,
        child: ContentWidth(
          child: ListView(
            key: const Key('trip-detail'),
            padding: const EdgeInsets.only(bottom: 96),
            children: [
              if (t['_offline'] == true) ListTile(leading: const Icon(Icons.cloud_off), title: Text(l.offlineData)),
              ListTile(
                leading: const Icon(Icons.local_shipping_outlined),
                title: Text(tripStatusText(l, status), key: const Key('trip-status')),
                subtitle: Text(
                  [
                    [t['from_name'] ?? '', t['from_text'] ?? ''].where((x) => '$x'.isNotEmpty).join(', '),
                    [t['to_name'] ?? '', t['to_text'] ?? ''].where((x) => '$x'.isNotEmpty).join(', '),
                  ].where((x) => x.isNotEmpty).join(' → '),
                ),
              ),
              ListTile(
                dense: true,
                title: Text(
                  [
                    t['vehicle_name'] ?? t['transporter_name'] ?? l.trip_noVehicle,
                    if ('${t['vehicle_no'] ?? ''}'.isNotEmpty) t['vehicle_no'],
                    if (t['driver_name'] != null) '${l.trip_driver}: ${t['driver_name']}',
                  ].join(' · '),
                ),
                subtitle: Text(
                  [
                    '${l.trip_plannedOn}: ${tripTime(t['planned_at'])}',
                    if (t['departed_at'] != null) '${l.trip_departed}: ${tripTime(t['departed_at'])}',
                    if (t['arrived_at'] != null) '${l.trip_arrived}: ${tripTime(t['arrived_at'])}',
                    if (t['distance_km'] != null) l.trip_km(_n(t['distance_km'])),
                    if (t['fuel_l'] != null) '${l.trip_fuel}: ${_n(t['fuel_l'])}',
                    if (seeMoney && t['freight'] != null)
                      '${l.freight}: ${_n(t['freight'])} · ${t['freight_by'] == 'buyer' ? l.buyer : l.farm}',
                  ].join('\n'),
                ),
              ),
              if (open && canEdit)
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: Tokens.md),
                  child: Wrap(
                    spacing: Tokens.sm,
                    runSpacing: Tokens.sm,
                    children: [
                      if (status == 'planned')
                        FilledButton.icon(
                          key: const Key('trip-depart'),
                          onPressed: _busy ? null : _depart,
                          icon: const Icon(Icons.play_arrow),
                          label: Text(l.trip_depart),
                        ),
                      FilledButton.tonalIcon(
                        key: const Key('trip-deliver'),
                        onPressed: _busy ? null : _deliver,
                        icon: const Icon(Icons.flag_outlined),
                        label: Text(l.trip_deliver),
                      ),
                      TextButton(
                        key: const Key('trip-cancel'),
                        onPressed: _busy
                            ? null
                            : () => _confirm(l.trip_cancelQ, () => _run(() => _repo.cancel(widget.tripId))),
                        child: Text(l.trip_cancel),
                      ),
                    ],
                  ),
                ),
              head(
                l.trip_coldChain,
                canEdit && status != 'cancelled'
                    ? TextButton.icon(
                        key: const Key('trip-add-reading'),
                        onPressed: _busy ? null : _reading,
                        icon: const Icon(Icons.thermostat),
                        label: Text(l.trip_addReading),
                      )
                    : null,
              ),
              ListTile(
                dense: true,
                leading: const Icon(Icons.ac_unit),
                trailing: ref.watch(canProvider('sensors.edit')) && open && t['_offline'] != true
                    ? IconButton(
                        key: const Key('trip-attach-logger'),
                        tooltip: l.trip_attachLogger,
                        icon: const Icon(Icons.sensors),
                        onPressed: _busy ? null : _attachLogger,
                      )
                    : null,
                title: Text(hasRange ? l.trip_range(_n(t['temp_min']), _n(t['temp_max'])) : l.trip_noRange),
                subtitle: Text(
                  [
                    if (hasRange) t['temp_source'] == 'catalogue' ? l.trip_rangeCatalogue : l.trip_rangeTrip,
                    if ((rd['count'] as num? ?? 0) > 0)
                      l.trip_readingsSummary('${rd['count']}', _n(rd['last']), _n(rd['min']), _n(rd['max']))
                    else
                      l.trip_noReadings,
                    for (final m in meters)
                      if (m['device_name'] != null) '${l.trip_logger}: ${m['device_name']}',
                  ].join('\n'),
                ),
              ),
              // Excursions and gaps: icon + words, never colour alone (RULES §14).
              for (final e in ex)
                ListTile(
                  key: Key('trip-excursion-${e['id']}'),
                  leading: Icon(Icons.warning_amber_rounded, color: theme.colorScheme.error),
                  title: Text(l.trip_excursion(_n(e['peak']), '${e['minutes']}')),
                  subtitle: Text(
                    '${tripTime(e['started_at'])} → ${tripTime(e['ended_at'])}${e['ongoing'] == true ? ' · ${l.trip_ongoing}' : ''}',
                  ),
                ),
              for (final g in gaps)
                ListTile(
                  dense: true,
                  leading: const Icon(Icons.timelapse),
                  title: Text(l.trip_gap('${g['minutes']}')),
                  subtitle: Text('${tripTime(g['from'])} → ${tripTime(g['to'])}'),
                ),
              head(
                l.trip_loads,
                canEdit && open && t['_offline'] != true
                    ? TextButton.icon(
                        key: const Key('trip-add-load'),
                        onPressed: _busy ? null : _addLoad,
                        icon: const Icon(Icons.add),
                        label: Text(l.trip_addLoad),
                      )
                    : null,
              ),
              if (loads.isEmpty) ListTile(dense: true, title: Text(l.trip_noLoads)),
              for (final x in loads)
                ListTile(
                  key: Key('trip-load-${x['id']}'),
                  leading: Icon(x['lot_cold_excursion'] == true ? Icons.thermostat : Icons.inventory_outlined),
                  title: Text('${x['label'] ?? x['ref_type']}'),
                  subtitle: Text(
                    [
                      if (x['qty'] != null) '${_n(x['qty'])} ${x['unit'] ?? ''}',
                      if (x['lot_cold_excursion'] == true) l.trip_excursionFlag,
                      if ('${x['note'] ?? ''}'.isNotEmpty) x['note'],
                    ].join(' · '),
                  ),
                  trailing: canEdit && open && t['_offline'] != true
                      ? IconButton(
                          tooltip: l.remove,
                          icon: const Icon(Icons.close),
                          onPressed: _busy ? null : () => _run(() => _repo.removeLoad(widget.tripId, '${x['id']}')),
                        )
                      : null,
                ),
              head(l.trip_proof),
              if (status == 'delivered')
                ListTile(
                  dense: true,
                  leading: const Icon(Icons.how_to_reg_outlined),
                  title: Text(
                    [
                      if ('${t['received_by'] ?? ''}'.isNotEmpty) '${l.trip_receivedBy}: ${t['received_by']}',
                      if (t['condition'] != null) '${l.trip_condition}: ${tripConditionLabel(l, '${t['condition']}')}',
                    ].join('\n'),
                  ),
                ),
              if (t['_offline'] != true)
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: Tokens.md),
                  child: PhotoStrip(
                    entity: 'trips',
                    entityId: widget.tripId,
                    canAdd: ref.watch(canProvider('trips.create')) || canEdit,
                    canRemove: canEdit,
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

class _AskDialog extends StatefulWidget {
  const _AskDialog({required this.title, required this.fields, this.extra});
  final String title;
  final List<(String, String, bool)> fields;
  final Widget Function(StateSetter set)? extra;

  @override
  State<_AskDialog> createState() => _AskDialogState();
}

class _AskDialogState extends State<_AskDialog> {
  late final _cs = {for (final f in widget.fields) f.$1: TextEditingController()};

  @override
  void dispose() {
    for (final c in _cs.values) {
      c.dispose();
    }
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return AlertDialog(
      title: Text(widget.title),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final f in widget.fields)
              TextField(
                key: Key('trip-ask-${f.$1}'),
                controller: _cs[f.$1],
                keyboardType: f.$3 ? const TextInputType.numberWithOptions(decimal: true, signed: true) : null,
                decoration: InputDecoration(labelText: f.$2),
              ),
            ?widget.extra?.call(setState),
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(), child: Text(l.cancel)),
        FilledButton(
          key: const Key('trip-ask-ok'),
          onPressed: () => Navigator.of(context).pop({for (final e in _cs.entries) e.key: e.value.text}),
          child: Text(l.save),
        ),
      ],
    );
  }
}
