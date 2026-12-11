import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/theme/app_theme.dart';
import '../../core/access/org_access.dart';
import '../../core/network/api_client.dart';
import '../../core/network/api_exception.dart';
import '../../l10n/gen/app_localizations.dart';
import '../../shared/widgets/paged_list_view.dart';

/// Alert thresholds and cost rates of the org (GET/PUT /v1/insights/settings; RULES §5–§6). Cost rates come only
/// for roles that see money; saving needs settings.edit.
class AlertSettings {
  const AlertSettings({required this.thresholds, required this.costs, required this.defaults});
  final Map<String, dynamic> thresholds;
  final Map<String, dynamic>? costs;
  final Map<String, dynamic> defaults;

  factory AlertSettings.fromJson(Map<String, dynamic> j) => AlertSettings(
    thresholds: (j['thresholds'] as Map).cast<String, dynamic>(),
    costs: (j['costs'] as Map?)?.cast<String, dynamic>(),
    defaults: (j['defaults'] as Map?)?.cast<String, dynamic>() ?? const {},
  );
}

class AlertSettingsNotifier extends AsyncNotifier<AlertSettings> {
  @override
  Future<AlertSettings> build() async {
    try {
      final r = await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/insights/settings');
      return AlertSettings.fromJson(r.data!);
    } catch (e) {
      throw ApiException.from(e);
    }
  }

  Future<void> save(Map<String, dynamic> body) async {
    try {
      final r = await ref.read(dioProvider).put<Map<String, dynamic>>('/v1/insights/settings', data: body);
      state = AsyncData(AlertSettings.fromJson(r.data!));
    } catch (e) {
      throw ApiException.from(e);
    }
  }
}

final alertSettingsProvider = AsyncNotifierProvider.autoDispose<AlertSettingsNotifier, AlertSettings>(
  AlertSettingsNotifier.new,
);

/// Threshold keys in display order (integers are whole numbers).
const thresholdKeys = [
  'yield_drop_pct',
  'plant_drop_pct',
  'input_over_pct',
  'budget_warn_pct',
  'expiry_days',
  'overdue_task_days',
  'worker_owed_days',
  'attendance_hour',
  'visitor_close_hour',
  'sensor_silent_hours',
  'battery_low_pct',
  'solar_low_pct',
  ...livestockThresholdKeys,
];

/// Livestock thresholds (M12-B5): shown only while the livestock module is on (they are kept either way).
const livestockThresholdKeys = [
  'milk_drop_pct',
  'no_heat_days',
  'birth_due_days',
  'dose_due_days',
  'flock_mortality_pct',
  'thi_max',
  'activity_spike_pct',
  'activity_drop_pct',
];
const _intKeys = {
  'expiry_days',
  'overdue_task_days',
  'worker_owed_days',
  'attendance_hour',
  'visitor_close_hour',
  'sensor_silent_hours',
  'no_heat_days',
  'birth_due_days',
  'dose_due_days',
};
const costKeys = ['energy_rate', 'fuel_rate', 'water_rate', 'machine_hours_per_year'];

String settingLabel(AppLocalizations l, String key) => switch (key) {
  'plant_drop_pct' => l.th_plant_drop_pct,
  'yield_drop_pct' => l.th_yield_drop_pct,
  'input_over_pct' => l.th_input_over_pct,
  'budget_warn_pct' => l.th_budget_warn_pct,
  'expiry_days' => l.th_expiry_days,
  'overdue_task_days' => l.th_overdue_task_days,
  'sensor_silent_hours' => l.th_sensor_silent_hours,
  'battery_low_pct' => l.th_battery_low_pct,
  'worker_owed_days' => l.th_worker_owed_days,
  'attendance_hour' => l.th_attendance_hour,
  'visitor_close_hour' => l.th_visitor_close_hour,
  'solar_low_pct' => l.th_solar_low_pct,
  'milk_drop_pct' => l.th_milk_drop_pct,
  'no_heat_days' => l.th_no_heat_days,
  'birth_due_days' => l.th_birth_due_days,
  'dose_due_days' => l.th_dose_due_days,
  'flock_mortality_pct' => l.th_flock_mortality_pct,
  'thi_max' => l.th_thi_max,
  'activity_spike_pct' => l.th_activity_spike_pct,
  'activity_drop_pct' => l.th_activity_drop_pct,
  'energy_rate' => l.cost_energy_rate,
  'fuel_rate' => l.cost_fuel_rate,
  'water_rate' => l.cost_water_rate,
  'machine_hours_per_year' => l.cost_machine_hours_per_year,
  _ => key,
};

class AlertSettingsPage extends ConsumerWidget {
  const AlertSettingsPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final s = ref.watch(alertSettingsProvider);
    return Scaffold(
      appBar: AppBar(title: Text(l.alertsCosts)),
      body: ContentWidth(
        child: s.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => Center(child: Text(ApiException.from(e).message)),
          data: (v) => _Form(key: ValueKey(v), settings: v, canEdit: ref.watch(canProvider('settings.edit'))),
        ),
      ),
    );
  }
}

class _Form extends ConsumerStatefulWidget {
  const _Form({super.key, required this.settings, required this.canEdit});
  final AlertSettings settings;
  final bool canEdit;
  @override
  ConsumerState<_Form> createState() => _FormState();
}

class _FormState extends ConsumerState<_Form> {
  late final Map<String, TextEditingController> _c = {
    for (final k in thresholdKeys) 't.$k': TextEditingController(text: _fmt(widget.settings.thresholds[k])),
    if (widget.settings.costs != null)
      for (final k in costKeys) 'c.$k': TextEditingController(text: _fmt(widget.settings.costs![k])),
  };
  late bool _overheads = widget.settings.costs?['overheads_share'] == true;
  Map<String, String> _errors = {};
  bool _saving = false;

  static String _fmt(Object? v) {
    if (v is! num) return '';
    return v == v.roundToDouble() ? v.toInt().toString() : v.toString();
  }

  @override
  void dispose() {
    for (final c in _c.values) {
      c.dispose();
    }
    super.dispose();
  }

  Map<String, dynamic> _section(String prefix, List<String> keys) => {
    for (final k in keys)
      k: _intKeys.contains(k)
          ? int.tryParse(_c['$prefix.$k']!.text.trim()) ?? -1
          : num.tryParse(_c['$prefix.$k']!.text.trim().replaceAll(',', '.')) ?? -1,
  };

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    setState(() {
      _saving = true;
      _errors = {};
    });
    final body = <String, dynamic>{
      'thresholds': _section('t', thresholdKeys),
      if (widget.settings.costs != null) 'costs': {..._section('c', costKeys), 'overheads_share': _overheads},
    };
    try {
      await ref.read(alertSettingsProvider.notifier).save(body);
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.saved)));
    } on ApiException catch (e) {
      if (!mounted) return;
      setState(() => _errors = e.fields);
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(e.message)));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  void _reset() {
    final d = widget.settings.defaults;
    final th = (d['thresholds'] as Map?) ?? const {};
    final cs = (d['costs'] as Map?) ?? const {};
    setState(() {
      for (final k in thresholdKeys) {
        _c['t.$k']!.text = _fmt(th[k]);
      }
      if (widget.settings.costs != null) {
        for (final k in costKeys) {
          _c['c.$k']!.text = _fmt(cs[k]);
        }
        _overheads = cs['overheads_share'] == true;
      }
    });
  }

  Widget _field(AppLocalizations l, String prefix, String key) {
    final id = '$prefix.$key';
    final errKey = prefix == 't' ? 'thresholds.$key' : 'costs.$key';
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.xs),
      child: TextField(
        key: Key('setting-$key'),
        controller: _c[id],
        enabled: widget.canEdit,
        keyboardType: TextInputType.numberWithOptions(decimal: !_intKeys.contains(key)),
        decoration: InputDecoration(labelText: settingLabel(l, key), errorText: _errors[errKey]),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final head = Theme.of(context).textTheme.titleSmall;
    return ListView(
      padding: const EdgeInsets.symmetric(vertical: Tokens.sm),
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.sm, Tokens.md, 0),
          child: Text(l.alertRules, style: head),
        ),
        for (final k in thresholdKeys)
          if (!livestockThresholdKeys.contains(k)) _field(l, 't', k),
        if (ref.watch(canProvider('livestock.view'))) ...[
          Padding(
            padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 0),
            child: Text(l.livestockAlerts, style: head),
          ),
          for (final k in livestockThresholdKeys) _field(l, 't', k),
        ],
        if (widget.settings.costs != null) ...[
          Padding(
            padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 0),
            child: Text(l.costRates, style: head),
          ),
          for (final k in costKeys) _field(l, 'c', k),
          SwitchListTile(
            key: const Key('setting-overheads_share'),
            title: Text(l.cost_overheads_share),
            value: _overheads,
            onChanged: widget.canEdit ? (v) => setState(() => _overheads = v) : null,
          ),
        ],
        if (widget.canEdit)
          Padding(
            padding: const EdgeInsets.all(Tokens.md),
            child: Wrap(
              spacing: Tokens.sm,
              runSpacing: Tokens.sm,
              alignment: WrapAlignment.end,
              children: [
                TextButton(
                  key: const Key('settings-reset'),
                  onPressed: _saving ? null : _reset,
                  child: Text(l.resetDefaults),
                ),
                FilledButton(key: const Key('settings-save'), onPressed: _saving ? null : _save, child: Text(l.save)),
              ],
            ),
          ),
      ],
    );
  }
}
