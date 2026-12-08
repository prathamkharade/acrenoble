import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/network/api_exception.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../data/admin_repository.dart';

// Admin panel reference data (TODO 12): countries, units, regions, full plan editor and catalogue item edit.
// Desktop-first and English only, like the rest of the admin panel.

final _countriesProvider = FutureProvider.autoDispose<List<Map<String, dynamic>>>((ref) async {
  final r = await ref.read(entityApiProvider).get('/v1/ref/countries');
  return (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
});

final _unitsProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>((ref, country) async {
  final r = await ref.read(entityApiProvider).get('/v1/ref/units', {'country': country});
  return (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
});

final _regionsProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, (String, String?)>((ref, k) async {
  final r = await ref.read(entityApiProvider).get('/v1/ref/regions', {
    'country': k.$1,
    if (k.$2 == null) 'level': 'state' else 'parent': k.$2,
  });
  return (r['items'] as List? ?? const []).cast<Map<String, dynamic>>();
});

void _snack(BuildContext context, String s) => ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(s)));

const _dateFormats = ['dd/MM/yyyy', 'MM/dd/yyyy', 'yyyy-MM-dd', 'dd-MM-yyyy', 'dd.MM.yyyy'];
const _unitKinds = ['area', 'weight', 'volume', 'count', 'length', 'energy', 'time'];

List<FieldSpec> _countryFields() => [
  const FieldSpec('code', 'Code (ISO 3166-1, e.g. NP)', FieldKind.text, required: true, createOnly: true),
  const FieldSpec('name', 'Name', FieldKind.text, required: true),
  const FieldSpec('currency', 'Currency (ISO 4217, e.g. NPR)', FieldKind.text, required: true),
  const FieldSpec('currency_symbol', 'Currency symbol', FieldKind.text),
  const FieldSpec('locale', 'Locale (e.g. ne-NP)', FieldKind.text, required: true),
  FieldSpec('date_format', 'Date format', FieldKind.choice, options: [for (final f in _dateFormats) (f, f)]),
  const FieldSpec('time_format', 'Clock', FieldKind.choice, options: [('24', '24 hour'), ('12', '12 hour')]),
  const FieldSpec('week_start', 'Week starts (1 = Monday … 7 = Sunday)', FieldKind.integer, min: 1, max: 7),
  const FieldSpec('default_area_unit', 'Default area unit (unit code)', FieldKind.text),
  const FieldSpec('weight_unit', 'Weight unit (unit code)', FieldKind.text),
  const FieldSpec('volume_unit', 'Volume unit (unit code)', FieldKind.text),
  const FieldSpec('tax_name', 'Tax name (e.g. GST, VAT)', FieldKind.text),
  const FieldSpec('languages', 'Languages (2-letter codes)', FieldKind.lines),
];

Map<String, dynamic> _countryBody(Map<String, dynamic> b) => {
  ...b,
  if (b['time_format'] != null) 'time_format': int.tryParse('${b['time_format']}'),
  if (b['code'] != null) 'code': '${b['code']}'.toUpperCase(),
  if (b['currency'] != null) 'currency': '${b['currency']}'.toUpperCase(),
};

/// Countries: list, add (code, name, currency, locale, then the rest), edit.
class CountriesTab extends ConsumerWidget {
  const CountriesTab({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final api = ref.read(entityApiProvider);
    Future<void> edit(Map<String, dynamic>? c) async {
      final init = c == null ? null : {...c, 'time_format': '${c['time_format'] ?? ''}'};
      final body = await showRecordForm(
        context,
        title: c == null ? 'Add country' : 'Edit ${c['name']}',
        fields: _countryFields(),
        initial: init,
        keyPrefix: 'country',
      );
      if (body == null || body.isEmpty || !context.mounted) return;
      try {
        final b = _countryBody(body);
        if (c == null) {
          await api.post('/v1/admin/countries', b);
          final rest = {...b}..removeWhere((k, _) => const {'code', 'name', 'currency', 'locale'}.contains(k));
          if (rest.isNotEmpty) await api.patch('/v1/admin/countries/${b['code']}', 0, rest);
        } else {
          await api.patch('/v1/admin/countries/${c['code']}', 0, b);
        }
        if (context.mounted) _snack(context, 'Saved');
      } catch (e) {
        if (context.mounted) _snack(context, ApiException.from(e).message);
      }
      ref.invalidate(_countriesProvider);
    }

    return Scaffold(
      floatingActionButton: FloatingActionButton.extended(heroTag: null, 
        key: const Key('country-add'),
        onPressed: () => edit(null),
        icon: const Icon(Icons.add),
        label: const Text('Add country'),
      ),
      body: ref
          .watch(_countriesProvider)
          .when(
            loading: () => const Center(child: CircularProgressIndicator()),
            error: (e, _) => Center(child: Text(ApiException.from(e).message)),
            data: (cs) => ListView(
              padding: const EdgeInsets.only(bottom: 96),
              children: [
                for (final c in cs)
                  ListTile(
                    key: Key('country-${c['code']}'),
                    leading: CircleAvatar(child: Text('${c['code']}')),
                    title: Text('${c['name']}'),
                    subtitle: Text(
                      '${c['currency']} ${c['currency_symbol'] ?? ''} · ${c['locale']} · ${c['date_format'] ?? ''}'
                      ' · area ${c['default_area_unit'] ?? '–'} · tax ${c['tax_name'] ?? '–'}',
                    ),
                    trailing: const Icon(Icons.edit_outlined),
                    onTap: () => edit(c),
                  ),
              ],
            ),
          ),
    );
  }
}

/// Units of one country (plus global ones): list, add, edit names / factor / active.
class UnitsTab extends ConsumerStatefulWidget {
  const UnitsTab({super.key});

  @override
  ConsumerState<UnitsTab> createState() => _UnitsTabState();
}

class _UnitsTabState extends ConsumerState<UnitsTab> {
  var _country = 'IN';

  Future<void> _edit(Map<String, dynamic>? u) async {
    final names = (u?['names'] as Map?) ?? const {};
    final body = await showRecordForm(
      context,
      title: u == null ? 'Add unit' : 'Edit ${u['code']}',
      initial: u == null ? null : {...u, 'name_en': names['en'], 'name_hi': names['hi'], 'active': true},
      fields: [
        const FieldSpec('code', 'Code (e.g. bigha_np)', FieldKind.text, required: true, createOnly: true),
        FieldSpec('kind', 'Kind', FieldKind.choice, required: true, createOnly: true, options: [for (final k in _unitKinds) (k, k)]),
        const FieldSpec('name_en', 'Name (English)', FieldKind.text, required: true),
        const FieldSpec('name_hi', 'Name (Hindi)', FieldKind.text),
        const FieldSpec('to_base', 'Factor to the base unit (m², kg, l, …)', FieldKind.number, required: true, min: 0),
        const FieldSpec('country_code', 'Country (empty = everywhere)', FieldKind.text, createOnly: true),
        const FieldSpec('active', 'Active', FieldKind.toggle),
      ],
      keyPrefix: 'unit',
    );
    if (body == null || body.isEmpty || !mounted) return;
    final b = {...body};
    final en = b.remove('name_en') ?? names['en'], hi = b.remove('name_hi') ?? names['hi'];
    if (body.containsKey('name_en') || body.containsKey('name_hi') || u == null) {
      b['names'] = {'en': ?en, 'hi': ?hi};
    }
    final api = ref.read(entityApiProvider);
    try {
      if (u == null) {
        await api.post('/v1/admin/units', {...b, 'country_code': b['country_code'] ?? _country});
      } else {
        await api.patch('/v1/admin/units/${u['code']}', 0, b);
      }
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
    }
    ref.invalidate(_unitsProvider(_country));
  }

  @override
  Widget build(BuildContext context) {
    final countries = ref.watch(_countriesProvider).value ?? const [];
    return Scaffold(
      floatingActionButton: FloatingActionButton.extended(heroTag: null, 
        key: const Key('unit-add'),
        onPressed: () => _edit(null),
        icon: const Icon(Icons.add),
        label: const Text('Add unit'),
      ),
      body: Column(
        children: [
          _CountryPicker(countries: countries, value: _country, onChanged: (c) => setState(() => _country = c)),
          Expanded(
            child: ref
                .watch(_unitsProvider(_country))
                .when(
                  loading: () => const Center(child: CircularProgressIndicator()),
                  error: (e, _) => Center(child: Text(ApiException.from(e).message)),
                  data: (us) => ListView(
                    padding: const EdgeInsets.only(bottom: 96),
                    children: [
                      for (final u in us)
                        ListTile(
                          key: Key('unit-${u['code']}'),
                          title: Text('${u['code']} · ${(u['names'] as Map?)?['en'] ?? ''}'),
                          subtitle: Text('${u['kind']} · × ${u['to_base']} · ${u['country_code'] ?? 'everywhere'}'),
                          trailing: const Icon(Icons.edit_outlined),
                          onTap: () => _edit(u),
                        ),
                    ],
                  ),
                ),
          ),
        ],
      ),
    );
  }
}

/// States of a country and, on tap, their districts; add a state or a district (code, name, Hindi name, forecast
/// point).
class RegionsTab extends ConsumerStatefulWidget {
  const RegionsTab({super.key});

  @override
  ConsumerState<RegionsTab> createState() => _RegionsTabState();
}

class _RegionsTabState extends ConsumerState<RegionsTab> {
  var _country = 'IN';
  Map<String, dynamic>? _state;

  Future<void> _add() async {
    final district = _state != null;
    final body = await showRecordForm(
      context,
      title: district ? 'Add district to ${_state!['name']}' : 'Add state',
      fields: const [
        FieldSpec('code', 'Code (e.g. IN-MH or MH-PUNE)', FieldKind.text, required: true),
        FieldSpec('name', 'Name', FieldKind.text, required: true),
        FieldSpec('name_hi', 'Name (Hindi)', FieldKind.text),
        FieldSpec('forecast_lat', 'Forecast latitude', FieldKind.number, min: -90, max: 90),
        FieldSpec('forecast_lon', 'Forecast longitude', FieldKind.number, min: -180, max: 180),
      ],
      keyPrefix: 'region',
    );
    if (body == null || !mounted) return;
    final hi = body.remove('name_hi');
    try {
      await ref.read(entityApiProvider).post('/v1/admin/regions', {
        ...body,
        'country_code': _country,
        'level': district ? 'district' : 'state',
        'parent_id': ?_state?['id'],
        'names': {'en': body['name'], 'hi': ?hi},
      });
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
    }
    ref.invalidate(_regionsProvider((_country, _state?['id'] as String?)));
  }

  /// Rename (name, Hindi name, forecast point) or delete a state/district (M10c-B11). Delete is refused
  /// (409 region_in_use) while districts, farms, orgs or units use it.
  Future<void> _edit(Map<String, dynamic> r) async {
    final names = (r['names'] as Map?) ?? const {};
    final body = await showRecordForm(
      context,
      title: 'Edit ${r['code']}',
      initial: {'name': r['name'], 'name_hi': names['hi']},
      fields: const [
        FieldSpec('name', 'Name', FieldKind.text, required: true),
        FieldSpec('name_hi', 'Name (Hindi)', FieldKind.text),
        FieldSpec('forecast_lat', 'Forecast latitude', FieldKind.number, min: -90, max: 90),
        FieldSpec('forecast_lon', 'Forecast longitude', FieldKind.number, min: -180, max: 180),
      ],
      keyPrefix: 'region-edit',
    );
    if (body == null || body.isEmpty || !mounted) return;
    final hi = body.remove('name_hi');
    try {
      await ref.read(entityApiProvider).patch('/v1/admin/regions/${r['id']}', 0, {
        ...body,
        if (body.containsKey('name') || hi != null)
          'names': {...names.cast<String, dynamic>(), 'en': body['name'] ?? r['name'], 'hi': ?hi},
      });
    } catch (e) {
      if (mounted) _snack(context, ApiException.from(e).message);
    }
    ref.invalidate(_regionsProvider((_country, _state?['id'] as String?)));
  }

  Future<void> _delete(Map<String, dynamic> r) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        title: Text('Delete ${r['name']}?'),
        content: const Text('Only a region nothing uses can be deleted.'),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: const Text('Cancel')),
          FilledButton(
            key: const Key('region-delete-ok'),
            onPressed: () => Navigator.of(dc).pop(true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      await ref.read(entityApiProvider).delete('/v1/admin/regions/${r['id']}');
    } catch (e) {
      final x = ApiException.from(e);
      if (mounted) _snack(context, x.code == 'region_in_use' ? 'Districts, farms or units still use this region' : x.message);
    }
    ref.invalidate(_regionsProvider((_country, _state?['id'] as String?)));
  }

  @override
  Widget build(BuildContext context) {
    final countries = ref.watch(_countriesProvider).value ?? const [];
    final key = (_country, _state?['id'] as String?);
    return Scaffold(
      floatingActionButton: FloatingActionButton.extended(heroTag: null, 
        key: const Key('region-add'),
        onPressed: _add,
        icon: const Icon(Icons.add),
        label: Text(_state == null ? 'Add state' : 'Add district'),
      ),
      body: Column(
        children: [
          _CountryPicker(
            countries: countries,
            value: _country,
            onChanged: (c) => setState(() {
              _country = c;
              _state = null;
            }),
          ),
          if (_state != null)
            ListTile(
              leading: IconButton(
                tooltip: 'All states',
                icon: const Icon(Icons.arrow_back),
                onPressed: () => setState(() => _state = null),
              ),
              title: Text('Districts of ${_state!['name']}'),
            ),
          Expanded(
            child: ref
                .watch(_regionsProvider(key))
                .when(
                  loading: () => const Center(child: CircularProgressIndicator()),
                  error: (e, _) => Center(child: Text(ApiException.from(e).message)),
                  data: (rs) => rs.isEmpty
                      ? const EmptyState(icon: Icons.map_outlined, title: 'None yet')
                      : ListView(
                          padding: const EdgeInsets.only(bottom: 96),
                          children: [
                            for (final r in rs)
                              ListTile(
                                key: Key('region-${r['code']}'),
                                title: Text('${r['name']}'),
                                subtitle: Text('${r['code']}'),
                                trailing: Row(
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    PopupMenuButton<String>(
                                      key: Key('region-menu-${r['code']}'),
                                      onSelected: (v) => v == 'edit' ? _edit(r) : _delete(r),
                                      itemBuilder: (_) => const [
                                        PopupMenuItem(value: 'edit', child: Text('Rename')),
                                        PopupMenuItem(value: 'delete', child: Text('Delete')),
                                      ],
                                    ),
                                    if (_state == null) const Icon(Icons.chevron_right),
                                  ],
                                ),
                                onTap: _state == null ? () => setState(() => _state = r) : null,
                              ),
                          ],
                        ),
                ),
          ),
        ],
      ),
    );
  }
}

class _CountryPicker extends StatelessWidget {
  const _CountryPicker({required this.countries, required this.value, required this.onChanged});
  final List<Map<String, dynamic>> countries;
  final String value;
  final void Function(String) onChanged;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.all(8),
    child: DropdownButtonFormField<String>(
      key: const Key('admin-country'),
      initialValue: value,
      isExpanded: true,
      decoration: const InputDecoration(labelText: 'Country'),
      items: [
        for (final c in countries.isEmpty ? [<String, dynamic>{'code': value, 'name': value}] : countries)
          DropdownMenuItem(value: '${c['code']}', child: Text('${c['code']} · ${c['name']}')),
      ],
      onChanged: (v) => v == null ? null : onChanged(v),
    ),
  );
}

const _limitKeys = ['max_members', 'max_area_m2', 'max_plants', 'storage_mb', 'max_sensors'];
const _m2Per = {'acre': 4046.8564224, 'ha': 10000.0};

/// Plan areas are entered and shown in acres or hectares (M10c-B11): a whole number of hectares reads as
/// hectares, anything else as acres.
String _planAreaUnit(num? m2) => m2 != null && m2 % 10000 == 0 && m2 % 4046.8564224 != 0 ? 'ha' : 'acre';
num _planArea(num m2) {
  final v = m2 / _m2Per[_planAreaUnit(m2)]!;
  return v == v.roundToDouble() ? v.round() : double.parse(v.toStringAsFixed(2));
}

/// "40 acres (16.2 ha)" / "50 ha (123.6 acres)" for a plan's area limit.
String planAreaLabel(num? m2) {
  if (m2 == null) return 'unlimited';
  String n(double v) => (v >= 10 ? v.toStringAsFixed(0) : v.toStringAsFixed(1)).replaceAll(RegExp(r'\.0$'), '');
  final acres = n(m2 / 4046.8564224), ha = n(m2 / 10000);
  return _planAreaUnit(m2) == 'ha' ? '$ha ha ($acres acres)' : '$acres acres ($ha ha)';
}

/// Full plan form (create or edit): every limit, an empty limit = unlimited; features as lines; active.
Future<Map<String, dynamic>?> planForm(BuildContext context, Plan? p) async {
  final j = p?.json;
  final body = await showRecordForm(
    context,
    title: p == null ? 'New plan' : 'Edit ${p.name}',
    initial: j == null
        ? null
        : {
            ...j,
            'max_area_value': j['max_area_m2'] == null ? null : _planArea(j['max_area_m2'] as num),
            'max_area_unit': _planAreaUnit(j['max_area_m2'] as num?),
          },
    fields: const [
      FieldSpec('code', 'Code (lowercase, e.g. farm_plus)', FieldKind.text, required: true, createOnly: true),
      FieldSpec('name', 'Name', FieldKind.text, required: true),
      FieldSpec('max_members', 'Max members (empty = unlimited)', FieldKind.integer, min: 1),
      FieldSpec('max_area_value', 'Max area (empty = unlimited)', FieldKind.number, min: 0.01),
      FieldSpec('max_area_unit', 'Area unit', FieldKind.choice, options: [('acre', 'acres'), ('ha', 'hectares')]),
      FieldSpec('max_plants', 'Max plants (empty = unlimited)', FieldKind.integer, min: 1),
      FieldSpec('storage_mb', 'Storage MB (empty = unlimited)', FieldKind.integer, min: 1),
      FieldSpec('max_sensors', 'Max sensors (empty = unlimited)', FieldKind.integer, min: 0),
      FieldSpec('features', 'Features (one per line)', FieldKind.lines),
      FieldSpec('active', 'Active', FieldKind.toggle),
    ],
    keyPrefix: 'plan',
  );
  if (body == null || body.isEmpty) return null;
  final out = {...body};
  final unit = out.remove('max_area_unit') as String? ?? _planAreaUnit(j?['max_area_m2'] as num?);
  if (out.containsKey('max_area_value') || (j != null && unit != _planAreaUnit(j['max_area_m2'] as num?))) {
    final a = out.containsKey('max_area_value')
        ? out.remove('max_area_value') as num?
        : (j?['max_area_m2'] == null ? null : _planArea(j!['max_area_m2'] as num));
    out['max_area_m2'] = a == null ? null : a * _m2Per[unit]!;
  }
  final unlimited = [
    for (final k in _limitKeys)
      if (out.containsKey(k) && out[k] == null) k,
  ];
  out.removeWhere((k, v) => _limitKeys.contains(k) && v == null);
  if (unlimited.isNotEmpty && p != null) out['unlimited'] = unlimited;
  return out;
}

/// Catalogue item edit (TODO 12): name, brand, manufacturer (kind is fixed).
/// Catalogue item edit: name, brand, maker, parent crop (varieties and rootstocks) and the kind's attributes
/// as `key = value` lines (numbers and true/false are typed; the server checks keys against the kind's schema).
Future<Map<String, dynamic>?> catalogItemForm(BuildContext context, WidgetRef ref, CatalogItem x) async {
  final child = x.kind == 'variety' || x.kind == 'rootstock';
  final body = await showRecordForm(
    context,
    title: 'Edit ${x.name}',
    initial: {
      ...x.json,
      'attrs': [for (final e in x.attrs.entries) '${e.key} = ${e.value}'],
    },
    fields: [
      const FieldSpec('name', 'Name', FieldKind.text, required: true),
      const FieldSpec('brand', 'Brand', FieldKind.text),
      const FieldSpec('manufacturer', 'Manufacturer', FieldKind.text),
      if (child)
        FieldSpec(
          'parent_id',
          'Crop',
          FieldKind.ref,
          required: true,
          load: () => ref
              .read(entityApiProvider)
              .options('/v1/admin/catalog?filter[kind]=crop&sort=name', (c) => c['name'] as String? ?? ''),
        ),
      const FieldSpec('attrs', 'Attributes', FieldKind.lines, helper: 'One per line: key = value'),
    ],
    keyPrefix: 'catalog',
  );
  if (body == null || body['attrs'] is! List) return body;
  return {...body, 'attrs': parseAttrLines((body['attrs'] as List).cast<String>())};
}

/// `key = value` lines → attrs (numbers and true/false typed, other values as text).
Map<String, dynamic> parseAttrLines(List<String> lines) => {
  for (final line in lines)
    if (line.contains('='))
      line.substring(0, line.indexOf('=')).trim(): switch (line.substring(line.indexOf('=') + 1).trim()) {
        'true' => true,
        'false' => false,
        final v => num.tryParse(v) ?? v,
      },
};
