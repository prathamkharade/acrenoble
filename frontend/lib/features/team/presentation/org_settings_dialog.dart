import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/format/area_units.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../data/team_repository.dart';

const _dateFormats = ['dd/MM/yyyy', 'MM/dd/yyyy', 'yyyy-MM-dd', 'dd-MM-yyyy', 'dd.MM.yyyy'];

/// Settings → Farm settings (settings.edit): area unit, date and time format. Saved as the org's
/// overrides; every screen then shows and takes areas in that unit (stored as m²).
Future<void> showOrgSettings(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final lang = Localizations.localeOf(context).languageCode;
  final repo = ref.read(teamRepositoryProvider);
  final Map<String, dynamic> org;
  final List<AreaUnit> units;
  try {
    org = await repo.org();
    units = await ref.read(areaUnitsProvider.future);
  } catch (e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
    return;
  }
  if (!context.mounted) return;
  final format = (org['format'] as Map).cast<String, dynamic>();
  final overrides = {...((org['overrides'] as Map?) ?? const {}).cast<String, dynamic>()};
  var unit = format['area_unit'] as String? ?? 'acre';
  var date = format['date_format'] as String? ?? 'dd/MM/yyyy';
  var hours = (format['time_format'] as num?)?.toInt() ?? 12;
  final modulesOn = {for (final m in (org['modules_on'] as List? ?? const [])) m as String};
  final modulesBefore = {...modulesOn};
  final now = DateTime(2026, 12, 31, 14, 30);
  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(l.farmSettings),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            DropdownButtonFormField<String>(
              key: const Key('settings-area-unit'),
              initialValue: units.any((u) => u.code == unit) ? unit : null,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.areaUnit),
              items: [
                for (final u in units)
                  DropdownMenuItem(
                    value: u.code,
                    child: Text(u.label(lang), overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: (v) => set(() => unit = v ?? unit),
            ),
            DropdownButtonFormField<String>(
              key: const Key('settings-date-format'),
              initialValue: _dateFormats.contains(date) ? date : null,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.dateFormat),
              items: [
                for (final f in _dateFormats)
                  DropdownMenuItem(
                    value: f,
                    child: Text(OrgFormat(dateFormat: f).date(now)),
                  ),
              ],
              onChanged: (v) => set(() => date = v ?? date),
            ),
            DropdownButtonFormField<int>(
              initialValue: hours,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.timeFormat),
              items: [
                DropdownMenuItem(value: 12, child: Text(l.hours12)),
                DropdownMenuItem(value: 24, child: Text(l.hours24)),
              ],
              onChanged: (v) => set(() => hours = v ?? hours),
            ),
            // RULES §3: optional modules, off until switched on; off hides them and keeps every row.
            Padding(
              padding: const EdgeInsets.only(top: 16),
              child: Align(alignment: AlignmentDirectional.centerStart, child: Text(l.thingsWeDo, style: Theme.of(dc).textTheme.titleSmall)),
            ),
            SwitchListTile(
              key: const Key('settings-module-livestock'),
              contentPadding: EdgeInsets.zero,
              title: Text(l.livestockModule),
              subtitle: Text(l.livestockModuleHelp),
              value: modulesOn.contains('livestock'),
              onChanged: (v) => set(() => v ? modulesOn.add('livestock') : modulesOn.remove('livestock')),
            ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('settings-save'),
            onPressed: () => Navigator.of(dc).pop(true),
            child: Text(l.save),
          ),
        ],
      ),
    ),
  );
  if (ok != true || !context.mounted) return;
  try {
    await repo.updateSettings({
      'version': org['version'],
      'overrides': {...overrides, 'area_unit': unit, 'date_format': date, 'time_format': hours},
      'modules_on': modulesOn.toList(),
    });
    await ref.read(orgFormatProvider.notifier).reload();
    if (!_sameSet(modulesOn, modulesBefore)) ref.invalidate(orgAccessProvider); // show or hide the module's tab
  } catch (e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }
}

bool _sameSet(Set<String> a, Set<String> b) => a.length == b.length && a.containsAll(b);
