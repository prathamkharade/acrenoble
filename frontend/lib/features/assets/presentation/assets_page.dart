import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/assets_controllers.dart';
import '../data/assets_repository.dart';
import 'device_controls.dart';

String _fmt(num? n) => n == null ? '–' : (n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(1));

num? _num(TextEditingController c) => num.tryParse(c.text.trim().replaceAll(',', '.'));

void _snack(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

/// More → Machines & water: machines (service due, log hours, report breakdown), meters (add a
/// reading, offline), the farm's weather (last 7 days + forecast, add today's rain offline) and sensors
/// (health, latest values, add a device and show its token once).
class AssetsPage extends ConsumerStatefulWidget {
  const AssetsPage({super.key});

  @override
  ConsumerState<AssetsPage> createState() => _AssetsPageState();
}

class _AssetsPageState extends ConsumerState<AssetsPage> with TickerProviderStateMixin {
  TabController? _tc;
  List<String> _tabs = const [];

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final tabs = [
      if (ref.watch(canProvider('assets.view'))) 'machines',
      if (ref.watch(canProvider('water.view')) || ref.watch(canProvider('energy.view'))) 'meters',
      if (ref.watch(canProvider('weather.view'))) 'weather',
      if (ref.watch(canProvider('sensors.view'))) 'sensors',
    ];
    if (tabs.join() != _tabs.join()) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this)..addListener(() => setState(() {}));
      _tabs = tabs;
    }
    final current = tabs.isEmpty ? '' : tabs[_tc!.index];
    final fab = switch (current) {
      'machines' when ref.watch(canProvider('assets.create')) => AdaptiveFab(
        key: const Key('assets-add'),
        onPressed: _addMachine,
        icon: Icons.add,
        label: l.addMachine,
      ),
      'weather' when ref.watch(canProvider('weather.create')) => AdaptiveFab(
        key: const Key('weather-add'),
        onPressed: _addWeather,
        icon: Icons.water_drop_outlined,
        label: l.addWeather,
      ),
      'sensors' when ref.watch(canProvider('sensors.create')) => AdaptiveFab(
        key: const Key('sensor-add'),
        onPressed: _addSensor,
        icon: Icons.sensors,
        label: l.addSensor,
      ),
      _ => null,
    };
    return Scaffold(
      appBar: AppBar(
        title: Text(l.machinesWater),
        bottom: TabBar(
          controller: _tc,
          tabs: [
            for (final t in tabs)
              Tab(
                text: switch (t) {
                  'machines' => l.machines,
                  'meters' => l.meters,
                  'sensors' => l.sensors,
                  _ => l.weather,
                },
              ),
          ],
        ),
      ),
      floatingActionButton: fab,
      body: TabBarView(
        controller: _tc,
        children: [
          for (final t in tabs)
            switch (t) {
              'machines' => _List(
                path: '/v1/assets',
                empty: EmptyState(icon: Icons.agriculture_outlined, title: l.noMachines),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('asset-${r.name}'),
                    leading: const Icon(Icons.agriculture_outlined),
                    title: Text(r.name, overflow: TextOverflow.ellipsis),
                    subtitle: Wrap(
                      spacing: Tokens.sm,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: [
                        Text(l.hoursRun(_fmt(r.json['hour_meter'] as num?))),
                        if (r.json['service_due'] == true)
                          Chip(
                            avatar: const Icon(Icons.build_circle_outlined, size: 18),
                            label: Text(l.serviceDue),
                            visualDensity: VisualDensity.compact,
                          ),
                        if (r.json['status'] == 'in_repair') Text(l.inRepair),
                      ],
                    ),
                    trailing: const Icon(Icons.more_vert),
                    onTap: r.pending ? null : () => _assetActions(r),
                  ),
                ),
              ),
              'meters' => _List(
                path: '/v1/meters',
                empty: EmptyState(icon: Icons.speed_outlined, title: l.noMeters),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('meter-${r.name}'),
                    leading: const Icon(Icons.speed_outlined),
                    title: Text(r.name, overflow: TextOverflow.ellipsis),
                    subtitle: Text(
                      '${_fmt(r.json['last_value'] as num?)} ${r.json['unit'] ?? ''}'
                      '${r.json['last_ts'] != null ? ' · ${(r.json['last_ts'] as String).substring(0, 10)}' : ''}',
                    ),
                    trailing: const Icon(Icons.add),
                    onTap: () => _addReading(r),
                  ),
                ),
              ),
              'sensors' => _List(
                path: '/v1/devices',
                empty: EmptyState(icon: Icons.sensors_outlined, title: l.noSensors),
                item: (c, r) => _SensorTile(r),
              ),
              _ => const _WeatherTab(),
            },
        ],
      ),
    );
  }

  Future<bool?> _form(String title, List<Widget> fields, {String saveKey = 'assets-save'}) {
    final l = AppLocalizations.of(context);
    return showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        title: Text(title),
        scrollable: true,
        content: Column(mainAxisSize: MainAxisSize.min, children: fields),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(key: Key(saveKey), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
        ],
      ),
    );
  }

  TextField _numField(String key, TextEditingController c, String label) => TextField(
    key: Key(key),
    controller: c,
    keyboardType: const TextInputType.numberWithOptions(decimal: true, signed: true),
    decoration: InputDecoration(labelText: label),
  );

  Future<void> _addMachine() async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(assetsRepositoryProvider);
    List<AssetOption> types = const [];
    try {
      types = await repo.lookups('asset_type', Localizations.localeOf(context).languageCode);
    } catch (e) {
      if (mounted) _snack(context, e);
      return;
    }
    if (!mounted || types.isEmpty) return;
    final name = TextEditingController();
    final hours = TextEditingController();
    var type = types.first.id;
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.addMachine),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                key: const Key('asset-name'),
                controller: name,
                decoration: InputDecoration(labelText: l.name),
              ),
              DropdownButtonFormField<String>(
                key: const Key('asset-type'),
                initialValue: type,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.machineType),
                items: [
                  for (final t in types)
                    DropdownMenuItem(
                      value: t.id,
                      child: Text(t.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => type = v ?? type),
              ),
              _numField('asset-hours', hours, l.hourMeter),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('assets-save'),
              onPressed: () => Navigator.of(dc).pop(true),
              child: Text(l.save),
            ),
          ],
        ),
      ),
    );
    if (ok != true || !mounted || name.text.trim().isEmpty) return;
    try {
      await repo.createAsset({'name': name.text.trim(), 'type': type, 'hour_meter': ?_num(hours)});
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(assetListProvider('/v1/assets').notifier).refresh();
  }

  Future<void> _assetActions(AssetRow a) async {
    final l = AppLocalizations.of(context);
    final canEdit = ref.read(canProvider('assets.edit'));
    final canBreak = ref.read(canProvider('assets.create'));
    final choice = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true, // size to content; scroll on small phones with large text
      builder: (sc) => SafeArea(
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              ListTile(title: Text(a.name, style: Theme.of(sc).textTheme.titleMedium)),
              if (canEdit)
                ListTile(
                  key: const Key('asset-log-hours'),
                  leading: const Icon(Icons.timer_outlined),
                  title: Text(l.logHours),
                  onTap: () => Navigator.of(sc).pop('hours'),
                ),
              if (canBreak)
                ListTile(
                  key: const Key('asset-breakdown'),
                  leading: const Icon(Icons.car_repair_outlined),
                  title: Text(l.reportBreakdown),
                  onTap: () => Navigator.of(sc).pop('breakdown'),
                ),
            ],
          ),
        ),
      ),
    );
    if (!mounted || choice == null) return;
    final repo = ref.read(assetsRepositoryProvider);
    try {
      if (choice == 'hours') {
        final c = TextEditingController(text: _fmt(a.json['hour_meter'] as num?));
        if (await _form(l.logHours, [_numField('asset-hours-value', c, l.hourMeter)]) != true) return;
        final v = _num(c);
        if (v == null) return;
        await repo.logHours(a, v);
      } else {
        final desc = TextEditingController();
        var stopped = false;
        final ok = await showDialog<bool>(
          context: context,
          builder: (dc) => StatefulBuilder(
            builder: (dc, set) => AlertDialog(
              title: Text(l.reportBreakdown),
              scrollable: true,
              content: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  TextField(
                    key: const Key('breakdown-desc'),
                    controller: desc,
                    maxLines: 3,
                    decoration: InputDecoration(labelText: l.description),
                  ),
                  CheckboxListTile(
                    contentPadding: EdgeInsets.zero,
                    value: stopped,
                    title: Text(l.machineStopped),
                    onChanged: (v) => set(() => stopped = v ?? false),
                  ),
                ],
              ),
              actions: [
                TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
                FilledButton(onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
              ],
            ),
          ),
        );
        if (ok != true) return;
        await repo.reportBreakdown(a.id, desc.text.trim(), stopped);
      }
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(assetListProvider('/v1/assets').notifier).refresh();
  }

  Future<void> _addReading(AssetRow meter) async {
    final l = AppLocalizations.of(context);
    final c = TextEditingController();
    if (await _form('${l.addReading}: ${meter.name}', [
          _numField('reading-value', c, '${l.reading} (${meter.json['unit'] ?? ''})'),
        ]) !=
        true) {
      return;
    }
    final v = _num(c);
    if (v == null || !mounted) return;
    try {
      final online = await ref.read(assetsRepositoryProvider).addReading(meter.id, v);
      if (!online && mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      }
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(assetListProvider('/v1/meters').notifier).refresh();
  }

  Future<void> _addSensor() async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(assetsRepositoryProvider);
    List<AssetOption> models;
    try {
      models = await repo.sensorModels();
    } catch (e) {
      if (mounted) _snack(context, e);
      return;
    }
    if (!mounted || models.isEmpty) return;
    final name = TextEditingController(), ext = TextEditingController();
    var model = models.first.id;
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.addSensor),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              DropdownButtonFormField<String>(
                key: const Key('sensor-model'),
                initialValue: model,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.sensorModel),
                items: [
                  for (final m in models)
                    DropdownMenuItem(
                      value: m.id,
                      child: Text(m.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => model = v ?? model),
              ),
              TextField(
                key: const Key('sensor-ext'),
                controller: ext,
                decoration: InputDecoration(labelText: l.deviceId),
              ),
              TextField(
                key: const Key('sensor-name'),
                controller: name,
                decoration: InputDecoration(labelText: l.name),
              ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('sensor-save'),
              onPressed: () => Navigator.of(dc).pop(true),
              child: Text(l.save),
            ),
          ],
        ),
      ),
    );
    if (ok != true || !mounted || name.text.trim().isEmpty || ext.text.trim().isEmpty) return;
    try {
      final dev = await repo.createDevice(model, ext.text.trim(), name.text.trim());
      final token = dev['token'] as String?;
      if (token != null && mounted) await _showToken(token);
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(assetListProvider('/v1/devices').notifier).refresh();
  }

  Future<void> _showToken(String token) {
    final l = AppLocalizations.of(context);
    return showDialog<void>(
      context: context,
      builder: (dc) => AlertDialog(
        title: Text(l.deviceToken),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(l.deviceTokenHelp),
            const SizedBox(height: Tokens.md),
            SelectableText(token, key: const Key('sensor-token')),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Clipboard.setData(ClipboardData(text: token)),
            child: Text(l.copyToken),
          ),
          FilledButton(
            key: const Key('sensor-token-done'),
            onPressed: () => Navigator.of(dc).pop(),
            child: Text(l.done),
          ),
        ],
      ),
    );
  }

  Future<void> _addWeather() async {
    final l = AppLocalizations.of(context);
    final farm = ref.read(weatherProvider).value?['farm_id'];
    if (farm == null) return;
    final rain = TextEditingController(), tmin = TextEditingController(), tmax = TextEditingController();
    if (await _form(l.addWeather, [
          _numField('weather-rain', rain, l.rainMm),
          _numField('weather-tmin', tmin, l.tempMin),
          _numField('weather-tmax', tmax, l.tempMax),
        ], saveKey: 'weather-save') !=
        true) {
      return;
    }
    if (_num(rain) == null && _num(tmin) == null && _num(tmax) == null) return;
    final n = DateTime.now();
    final date = '${n.year}-${n.month.toString().padLeft(2, '0')}-${n.day.toString().padLeft(2, '0')}';
    try {
      await ref.read(assetsRepositoryProvider).addWeather({
        'farm_id': farm,
        'date': date,
        'rain_mm': ?_num(rain),
        'tmin': ?_num(tmin),
        'tmax': ?_num(tmax),
      });
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(weatherProvider.notifier).refresh();
  }
}

class _WeatherTab extends ConsumerWidget {
  const _WeatherTab();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final w = ref.watch(weatherProvider);
    return ContentWidth(
      child: w.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message),
        data: (d) {
          final days = (d['days'] as List? ?? const []).cast<Map<String, dynamic>>();
          final fc = (d['forecast'] as List? ?? const []).cast<Map<String, dynamic>>();
          if (days.isEmpty && fc.isEmpty) return EmptyState(icon: Icons.wb_cloudy_outlined, title: l.noWeather);
          String line(Map<String, dynamic> x) => [
            if (x['tmin'] != null || x['tmax'] != null) '${_fmt(x['tmin'] as num?)}–${_fmt(x['tmax'] as num?)} °C',
            if (x['rain_mm'] != null) '${_fmt(x['rain_mm'] as num?)} mm',
            if (x['source'] == 'manual') l.manualEntry,
            if ((x['summary'] as String?)?.isNotEmpty == true) x['summary'],
          ].join(' · ');
          return RefreshIndicator(
            onRefresh: ref.read(weatherProvider.notifier).refresh,
            child: ListView(
              padding: const EdgeInsets.only(bottom: 96),
              children: [
                for (final x in days)
                  ListTile(
                    leading: Icon(x['source'] == 'manual' ? Icons.edit_note : Icons.wb_sunny_outlined),
                    title: Text(x['date'] as String? ?? ''),
                    subtitle: Text(line(x)),
                  ),
                if (fc.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, Tokens.xs),
                    child: Text(l.forecast, style: Theme.of(context).textTheme.titleSmall),
                  ),
                for (final x in fc.skip(1))
                  ListTile(
                    dense: true,
                    leading: const Icon(Icons.calendar_today_outlined),
                    title: Text(x['date'] as String? ?? ''),
                    subtitle: Text(line(x)),
                  ),
              ],
            ),
          );
        },
      ),
    );
  }
}

/// A device: health (silent / last data / battery) and, on tap, each metric's latest value and alert bounds.
class _SensorTile extends StatelessWidget {
  const _SensorTile(this.r);
  final AssetRow r;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final scheme = Theme.of(context).colorScheme;
    final silent = r.json['silent'] == true;
    final seen = r.json['last_seen'] as String?;
    final bat = r.json['battery'] as num?;
    final model = (r.json['model'] as Map?)?['model'] as String? ?? '';
    return Card(
      child: ListTile(
        key: Key('sensor-${r.name}'),
        leading: Icon(silent ? Icons.sensors_off_outlined : Icons.sensors, color: silent ? scheme.error : null),
        title: Text(r.name, overflow: TextOverflow.ellipsis),
        subtitle: Wrap(
          spacing: Tokens.sm,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            Text(model, overflow: TextOverflow.ellipsis),
            if (silent)
              Chip(
                avatar: Icon(Icons.warning_amber_outlined, size: 18, color: scheme.error),
                label: Text(seen == null ? l.neverSeen : l.sensorSilent),
                visualDensity: VisualDensity.compact,
              )
            else if (seen != null)
              Text(l.lastSeen(_when(seen))),
            if (bat != null) Text(l.battery(_fmt(bat))),
          ],
        ),
        trailing: const Icon(Icons.chevron_right),
        onTap: () => showModalBottomSheet<void>(
          context: context,
          isScrollControlled: true,
          showDragHandle: true,
          builder: (_) => SafeArea(
            child: ListView(
              shrinkWrap: true,
              padding: const EdgeInsets.only(bottom: Tokens.md),
              children: [
                ListTile(title: Text(r.name), subtitle: Text('$model · ${r.json['ext_id'] ?? ''}')),
                for (final m in ((r.json['meters'] as List?) ?? const []).cast<Map<String, dynamic>>())
                  ListTile(
                    key: Key('sensor-metric-${m['metric_key']}'),
                    dense: true,
                    title: Text(m['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                    subtitle: Text(
                      [
                        if (m['alert_min'] != null) l.alertBelow(_fmt(m['alert_min'] as num)),
                        if (m['alert_max'] != null) l.alertAbove(_fmt(m['alert_max'] as num)),
                      ].join(' · '),
                    ),
                    trailing: Text('${_fmt(m['last_value'] as num?)} ${m['unit'] ?? ''}'),
                  ),
                if ((r.json['model'] as Map?)?['actuator'] == true) DeviceControls(r.id),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// "14:05" today, else the date.
String _when(String iso) {
  final t = DateTime.tryParse(iso)?.toLocal();
  if (t == null) return '';
  final n = DateTime.now();
  String two(int x) => x.toString().padLeft(2, '0');
  return t.year == n.year && t.month == n.month && t.day == n.day
      ? '${two(t.hour)}:${two(t.minute)}'
      : '${t.year}-${two(t.month)}-${two(t.day)}';
}

class _List extends ConsumerWidget {
  const _List({required this.path, required this.empty, required this.item});
  final String path;
  final Widget empty;
  final Widget Function(BuildContext, AssetRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(assetListProvider(path));
    final ctrl = ref.read(assetListProvider(path).notifier);
    return ContentWidth(
      child: PagedListView<AssetRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        empty: empty,
        itemBuilder: item,
      ),
    );
  }
}
