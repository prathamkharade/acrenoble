import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/record_form.dart';

/// Field specs for machines, plans, breakdowns, meters, irrigation, lab tests, devices, interlocks and ingest keys
/// (backend internal/assets, internal/sensors) for [showRecordForm].
class AssetSpecs {
  AssetSpecs(this.ref, this.l, this.lang);
  final WidgetRef ref;
  final AppLocalizations l;
  final String lang;

  EntityApi get _api => ref.read(entityApiProvider);
  bool get _money => ref.read(seeMoneyProvider);

  FieldSpec get _notes => FieldSpec('notes', l.notesLabel, FieldKind.multiline);
  Future<FieldOptions> _farms() => _api.options('/v1/farms', (x) => x['name'] as String? ?? '');

  static const assetStatuses = ['active', 'in_repair', 'idle', 'sold', 'scrapped'];
  static const meterKinds = [
    'electricity', 'water_flow', 'water_level', 'fuel', 'rain', 'soil_moisture', 'soil_temp', 'air_temp', //
    'humidity', 'solar', 'grid_export', 'cold_store', 'machine_hours', 'other',
  ];
  static const cumulativeKinds = {'electricity', 'water_flow', 'fuel', 'solar', 'grid_export', 'machine_hours'};

  String statusLabel(String s) => switch (s) {
    'in_repair' => l.inRepair,
    'idle' => l.assetIdle,
    'sold' => l.assetSold,
    'scrapped' => l.assetScrapped,
    _ => l.assetActive,
  };

  String meterKindLabel(String k) => switch (k) {
    'electricity' => l.mkElectricity,
    'water_flow' => l.mkWaterFlow,
    'water_level' => l.mkWaterLevel,
    'fuel' => l.mkFuel,
    'rain' => l.mkRain,
    'soil_moisture' => l.mkSoilMoisture,
    'soil_temp' => l.mkSoilTemp,
    'air_temp' => l.mkAirTemp,
    'humidity' => l.mkHumidity,
    'solar' => l.mkSolar,
    'grid_export' => l.mkGridExport,
    'cold_store' => l.mkColdStore,
    'machine_hours' => l.mkMachineHours,
    _ => l.mkOther,
  };

  List<FieldSpec> asset() => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('type', l.machineType, FieldKind.choice, required: true, load: () => _api.lookups('asset_type', lang)),
    FieldSpec('status', l.statusLabel, FieldKind.choice, options: [for (final s in assetStatuses) (s, statusLabel(s))]),
    FieldSpec('farm_id', l.farm, FieldKind.ref, load: _farms),
    FieldSpec('code', l.assetCode, FieldKind.text),
    FieldSpec('serial', l.serialNo, FieldKind.text),
    FieldSpec('registration_no', l.registrationNo, FieldKind.text),
    FieldSpec('hour_meter', l.hourMeter, FieldKind.number, min: 0),
    FieldSpec('operator_id', l.operator, FieldKind.ref, load: _api.members),
    FieldSpec('purchase_on', l.purchasedOn, FieldKind.date),
    if (_money) FieldSpec('cost', l.costLabel, FieldKind.number, min: 0),
    if (_money) FieldSpec('hourly_rate', l.hourlyRate, FieldKind.number, min: 0),
    FieldSpec('useful_life_y', l.usefulLife, FieldKind.number, min: 0.1, helper: l.usefulLifeHelp),
    FieldSpec('warranty_until', l.warrantyUntil, FieldKind.date),
    FieldSpec('insurance_until', l.insuranceUntil, FieldKind.date),
    _notes,
  ];

  List<FieldSpec> plan() => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('every_hours', l.everyHours, FieldKind.number, min: 0.1, helper: l.everyHelp),
    FieldSpec('every_days', l.everyDays, FieldKind.integer, min: 1),
    FieldSpec('lead_hours', l.leadHours, FieldKind.number, min: 0),
    FieldSpec('lead_days', l.leadDays, FieldKind.integer, min: 0),
    FieldSpec('checklist', l.checklist, FieldKind.lines),
    FieldSpec('assignee_id', l.assignee, FieldKind.ref, load: _api.members),
    FieldSpec('active', l.activeLabel, FieldKind.toggle),
    _notes,
  ];

  List<FieldSpec> breakdown() => [
    FieldSpec('description', l.description, FieldKind.multiline),
    FieldSpec('date', l.date, FieldKind.date),
    FieldSpec('severity', l.severity, FieldKind.choice, options: [
      ('minor', l.bdMinor),
      ('normal', l.bdNormal),
      ('stopped', l.machineStopped),
    ]),
    FieldSpec('status', l.statusLabel, FieldKind.choice, options: [('open', l.openLabel), ('fixed', l.fixedLabel)]),
    FieldSpec('fixed_on', l.fixedOn, FieldKind.date),
    if (_money) FieldSpec('repair_cost', l.repairCost, FieldKind.number, min: 0),
    FieldSpec('downtime_hours', l.downtimeHours, FieldKind.number, min: 0),
    _notes,
  ];

  List<FieldSpec> meter() => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('kind', l.meterKind, FieldKind.choice, required: true, createOnly: true, options: [
      for (final k in meterKinds) (k, meterKindLabel(k)),
    ]),
    FieldSpec('unit', l.unit, FieldKind.text, required: true, helper: l.meterUnitHelp),
    FieldSpec('farm_id', l.farm, FieldKind.ref, required: true, createOnly: true, load: _farms),
    // M13-B6: a solar / export meter on the plant feeds its savings (machine page)
    FieldSpec(
      'target_id',
      l.eb_meterMachine,
      FieldKind.ref,
      createOnly: true,
      load: () => _api.options('/v1/assets', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec('alert_min', l.alertMin, FieldKind.number, min: -1e12),
    FieldSpec('alert_max', l.alertMax, FieldKind.number, min: -1e12),
    _notes,
  ];

  List<FieldSpec> irrigation() => [
    FieldSpec('farm_id', l.farm, FieldKind.ref, required: true, load: _farms),
    FieldSpec(
      'field_id',
      l.field,
      FieldKind.ref,
      load: () => _api.options('/v1/fields', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec(
      'plot_id',
      l.plot,
      FieldKind.ref,
      helper: l.irrigationPlotHelp,
      load: () => _api.options(
        '/v1/plots',
        (x) => [x['field_name'], x['name']].where((s) => s != null && '$s'.isNotEmpty).join(' · '),
      ),
    ),
    FieldSpec('qty', l.waterQty, FieldKind.number, required: true, min: 0),
    FieldSpec('unit', l.unit, FieldKind.choice, required: true, options: const [('l', 'l'), ('kl', 'kl'), ('m3', 'm³')]),
    FieldSpec('hours', l.pumpHours, FieldKind.number, min: 0),
    FieldSpec(
      'feature_id',
      l.waterSource,
      FieldKind.ref,
      load: () => _api.options('/v1/water-sources', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec(
      'meter_id',
      l.meter,
      FieldKind.ref,
      load: () => _api.options('/v1/meters', (x) => x['name'] as String? ?? ''),
    ),
    _notes,
  ];

  List<FieldSpec> labTest() => [
    FieldSpec('kind', l.testKind, FieldKind.choice, required: true, createOnly: true, options: [
      ('soil', l.soilTest),
      ('water', l.waterTest),
    ]),
    FieldSpec(
      'target_id',
      l.placeLabel,
      FieldKind.ref,
      required: true,
      createOnly: true,
      load: () async => [
        // "field|<id>" / "feature|<id>": split into target_type + target_id before sending
        for (final (id, n) in await _api.options('/v1/fields', (x) => '${l.field}: ${x['name']}')) ('field|$id', n),
        for (final (id, n) in await _api.options('/v1/water-sources', (x) => '${l.waterSource}: ${x['name']}'))
          ('feature|$id', n),
      ],
    ),
    FieldSpec('date', l.date, FieldKind.date, required: true),
    FieldSpec('depth_cm', l.depthCm, FieldKind.number, min: 0),
    FieldSpec('recommendations', l.recommendations, FieldKind.multiline),
    FieldSpec('next_due', l.nextDue, FieldKind.date),
    _notes,
  ];

  /// [transport] of the device's model: vendor-api devices pick their vendor cloud, LoRaWAN ones may pin the
  /// network server key their commands go through (default: the newest one with downlink settings).
  List<FieldSpec> device([String? transport]) => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('farm_id', l.farm, FieldKind.ref, load: _farms),
    if (transport == 'vendor-api')
      FieldSpec('connection_id', l.vendorConnection, FieldKind.ref,
          load: () => _api.options('/v1/vendor-connections', (x) => x['name'] as String? ?? '')),
    if (transport == 'lorawan' || transport == 'modbus-gw')
      FieldSpec('downlink_key_id', l.downlinkKey, FieldKind.ref, helper: l.downlinkKeyHelp, load: () async {
        final r = await _api.get('/v1/ingest-keys');
        return [
          for (final k in (r['items'] as List? ?? const []).cast<Map<String, dynamic>>())
            if (k['network'] != null) (k['id'] as String, k['name'] as String? ?? ''),
        ];
      }),
    _notes,
  ];

  List<FieldSpec> interlock(String deviceId) => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('kind', l.interlockKind, FieldKind.choice, required: true, options: [
      ('block', l.interlockBlock),
      ('stop', l.interlockStop),
    ]),
    FieldSpec(
      'meter_id',
      l.meter,
      FieldKind.ref,
      required: true,
      load: () => _api.options('/v1/meters', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec('op', l.whenValue, FieldKind.choice, required: true, options: [('below', l.isBelow), ('above', l.isAbove)]),
    FieldSpec('value', l.valueLabel, FieldKind.number, required: true, min: -1e12),
    FieldSpec('max_age_minutes', l.maxAgeMinutes, FieldKind.integer, min: 1, max: 10080, helper: l.maxAgeHelp),
    FieldSpec('active', l.activeLabel, FieldKind.toggle),
  ];

  List<FieldSpec> ingestKey() => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec('network', l.network, FieldKind.choice, options: const [('chirpstack', 'ChirpStack'), ('ttn', 'The Things Network')]),
    FieldSpec('downlink_url', l.downlinkUrl, FieldKind.text, helper: l.downlinkHelp),
    FieldSpec('downlink_app', l.downlinkApp, FieldKind.text),
    FieldSpec('downlink_token', l.downlinkToken, FieldKind.text, helper: l.downlinkTokenHelp),
  ];
}
