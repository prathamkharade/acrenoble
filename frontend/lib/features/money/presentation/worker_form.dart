import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../data/money_repository.dart';
import 'money_widgets.dart';

const personTypes = ['daily', 'permanent', 'seasonal', 'contract', 'family'];

String personTypeLabel(AppLocalizations l, String t) => switch (t) {
  'daily' => l.personType_daily,
  'permanent' => l.personType_permanent,
  'seasonal' => l.personType_seasonal,
  'contract' => l.personType_contract,
  'family' => l.personType_family,
  _ => t,
};

final _jobsProvider = FutureProvider.autoDispose.family<List<MoneyLookup>, String>(
  (ref, lang) => ref.read(moneyRepositoryProvider).lookups('job', lang),
);
final _skillsProvider = FutureProvider.autoDispose.family<List<MoneyLookup>, String>(
  (ref, lang) => ref.read(moneyRepositoryProvider).lookups('skill', lang),
);

String _ymd(DateTime d) =>
    '${d.year.toString().padLeft(4, '0')}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Add or edit a worker: name, type, phones, job, skills, wage (only with see_money), joined on,
/// lives on the farm, still working, notes. Edit sends only changed fields with the row version.
/// Returns the saved row, or null when cancelled or refused (the error is shown).
Future<MoneyRow?> showWorkerForm(BuildContext context, WidgetRef ref, {MoneyRow? person}) async {
  final lang = Localizations.localeOf(context).languageCode;
  List<MoneyLookup> jobs = const [], skills = const [];
  List<(String, String)> farms = const [];
  try {
    jobs = await ref.read(_jobsProvider(lang).future);
    skills = await ref.read(_skillsProvider(lang).future);
    farms = await ref.read(entityApiProvider).options('/v1/farms', (x) => x['name'] as String? ?? '');
  } catch (_) {} // offline without a copy: the pickers stay empty
  if (!context.mounted) return null;
  final body = await showDialog<Map<String, dynamic>>(
    context: context,
    builder: (_) => _WorkerForm(person: person, jobs: jobs, skills: skills, farms: farms, seeMoney: ref.read(seeMoneyProvider)),
  );
  if (body == null || body.isEmpty || !context.mounted) return null;
  final repo = ref.read(moneyRepositoryProvider);
  try {
    return person == null
        ? await repo.addWorker(body)
        : await repo.updateWorker(person.id, {...body, 'version': person.version});
  } catch (e) {
    if (context.mounted) showMoneyError(context, e);
    return null;
  }
}

class _WorkerForm extends StatefulWidget {
  const _WorkerForm({
    required this.person,
    required this.jobs,
    required this.skills,
    this.farms = const [],
    required this.seeMoney,
  });
  final MoneyRow? person;
  final List<MoneyLookup> jobs, skills;

  /// (id, name) of the farms the member may see: the worker's farm keeps them in farm-scoped lists.
  final List<(String, String)> farms;
  final bool seeMoney;

  @override
  State<_WorkerForm> createState() => _WorkerFormState();
}

class _WorkerFormState extends State<_WorkerForm> {
  late final Map<String, dynamic> _j = widget.person?.json ?? const {};
  late final _name = TextEditingController(text: _j['name'] as String? ?? '');
  late final _phone = TextEditingController(text: _j['phone'] as String? ?? '');
  late final _eName = TextEditingController(text: _j['emergency_contact_name'] as String? ?? '');
  late final _ePhone = TextEditingController(text: _j['emergency_phone'] as String? ?? '');
  late final _rate = TextEditingController(text: (_j['wage_rate'] as num?)?.toString() ?? '');
  late final _notes = TextEditingController(text: _j['notes'] as String? ?? '');
  late String _type = _j['type'] as String? ?? 'daily';
  late String? _job = _j['job'] as String?;
  late String? _farm = _j['farm_id'] as String?;
  late final Set<String> _skills = {for (final s in (_j['skills'] as List? ?? const [])) s as String};
  late String _wageType = _j['wage_type'] as String? ?? 'daily';
  late String? _joined = _j['joined_on'] as String?;
  late bool _accommodation = _j['accommodation'] == true;
  late bool _active = _j['active'] != false;

  bool get _editing => widget.person != null;

  @override
  void dispose() {
    for (final c in [_name, _phone, _eName, _ePhone, _rate, _notes]) {
      c.dispose();
    }
    super.dispose();
  }

  /// Only the fields that differ from the loaded row (all filled fields when adding).
  Map<String, dynamic> _body() {
    final out = <String, dynamic>{};
    void text(String key, TextEditingController c) {
      final v = c.text.trim();
      final old = _j[key] as String? ?? '';
      if (v != old) out[key] = v.isEmpty && _editing ? null : v;
      if (v.isEmpty && !_editing) out.remove(key);
    }

    text('name', _name);
    text('phone', _phone);
    text('emergency_contact_name', _eName);
    text('emergency_phone', _ePhone);
    text('notes', _notes);
    if (!_editing || _type != _j['type']) out['type'] = _type;
    if (_job != _j['job']) out['job'] = _job;
    if (_farm != _j['farm_id']) out['farm_id'] = _farm;
    final oldSkills = {for (final s in (_j['skills'] as List? ?? const [])) s as String};
    if (_skills.length != oldSkills.length || !_skills.containsAll(oldSkills)) out['skills'] = _skills.toList();
    if (widget.seeMoney) {
      final rate = double.tryParse(_rate.text.trim());
      if (rate != (_j['wage_rate'] as num?)?.toDouble()) out['wage_rate'] = rate;
      if (rate != null && _wageType != _j['wage_type']) out['wage_type'] = _wageType;
    }
    if (_joined != _j['joined_on']) out['joined_on'] = _joined;
    if (_accommodation != (_j['accommodation'] == true)) out['accommodation'] = _accommodation;
    if (_editing && _active != (_j['active'] != false)) out['active'] = _active;
    return out;
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return AlertDialog(
      title: Text(_editing ? l.editWorker : l.addWorker),
      scrollable: true,
      content: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            key: const Key('worker-name'),
            controller: _name,
            autofocus: !_editing,
            decoration: InputDecoration(labelText: l.name),
            onChanged: (_) => setState(() {}),
          ),
          DropdownButtonFormField<String>(
            key: const Key('worker-type'),
            initialValue: personTypes.contains(_type) ? _type : 'daily',
            isExpanded: true,
            decoration: InputDecoration(labelText: l.workerType),
            items: [for (final t in personTypes) DropdownMenuItem(value: t, child: Text(personTypeLabel(l, t)))],
            onChanged: (v) => setState(() => _type = v ?? _type),
          ),
          TextField(
            key: const Key('worker-phone'),
            controller: _phone,
            keyboardType: TextInputType.phone,
            decoration: InputDecoration(labelText: l.phoneOptional),
          ),
          if (widget.farms.isNotEmpty)
            DropdownButtonFormField<String?>(
              key: const Key('worker-farm'),
              initialValue: widget.farms.any((f) => f.$1 == _farm) ? _farm : null,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.farm, helperText: l.workerFarmHelp),
              items: [
                DropdownMenuItem(value: null, child: Text(l.allFarms)),
                for (final f in widget.farms)
                  DropdownMenuItem(
                    value: f.$1,
                    child: Text(f.$2, overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: (v) => setState(() => _farm = v),
            ),
          if (widget.jobs.isNotEmpty)
            DropdownButtonFormField<String?>(
              key: const Key('worker-job'),
              initialValue: widget.jobs.any((j) => j.id == _job) ? _job : null,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.job),
              items: [
                const DropdownMenuItem(value: null, child: Text('—')),
                for (final j in widget.jobs)
                  DropdownMenuItem(
                    value: j.id,
                    child: Text(j.label, overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: (v) => setState(() => _job = v),
            ),
          if (widget.skills.isNotEmpty) ...[
            const SizedBox(height: Tokens.sm),
            Align(
              alignment: Alignment.centerLeft,
              child: Text(l.skills, style: Theme.of(context).textTheme.labelLarge),
            ),
            Wrap(
              spacing: Tokens.xs,
              runSpacing: Tokens.xs,
              children: [
                for (final s in widget.skills)
                  FilterChip(
                    key: Key('worker-skill-${s.label}'),
                    label: Text(s.label),
                    selected: _skills.contains(s.id),
                    onSelected: (v) => setState(() => v ? _skills.add(s.id) : _skills.remove(s.id)),
                  ),
              ],
            ),
          ],
          if (widget.seeMoney) ...[
            DropdownButtonFormField<String>(
              key: const Key('worker-wage-type'),
              initialValue: _wageType,
              isExpanded: true,
              decoration: InputDecoration(labelText: l.wageType),
              items: [
                DropdownMenuItem(value: 'daily', child: Text(l.wageDaily)),
                DropdownMenuItem(value: 'monthly', child: Text(l.wageMonthly)),
                DropdownMenuItem(value: 'piece', child: Text(l.wagePiece)),
              ],
              onChanged: (v) => setState(() => _wageType = v ?? _wageType),
            ),
            TextField(
              key: const Key('worker-wage'),
              controller: _rate,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              inputFormatters: [FilteringTextInputFormatter.allow(RegExp(r'[0-9.]'))],
              decoration: InputDecoration(labelText: _wageType == 'daily' ? l.dailyWage : l.wageRate),
            ),
          ],
          ListTile(
            contentPadding: EdgeInsets.zero,
            title: Text(l.joinedOn),
            subtitle: Text(_joined ?? '—'),
            trailing: const Icon(Icons.event),
            onTap: () async {
              final d = await showDatePicker(
                context: context,
                initialDate: DateTime.tryParse(_joined ?? '') ?? DateTime.now(),
                firstDate: DateTime(1950),
                lastDate: DateTime.now(),
              );
              if (d != null) setState(() => _joined = _ymd(d));
            },
          ),
          TextField(
            controller: _eName,
            decoration: InputDecoration(labelText: l.emergencyName),
          ),
          TextField(
            controller: _ePhone,
            keyboardType: TextInputType.phone,
            decoration: InputDecoration(labelText: l.emergencyPhone),
          ),
          SwitchListTile(
            contentPadding: EdgeInsets.zero,
            title: Text(l.accommodation),
            value: _accommodation,
            onChanged: (v) => setState(() => _accommodation = v),
          ),
          if (_editing)
            SwitchListTile(
              key: const Key('worker-active'),
              contentPadding: EdgeInsets.zero,
              title: Text(l.workerActive),
              value: _active,
              onChanged: (v) => setState(() => _active = v),
            ),
          TextField(
            controller: _notes,
            maxLines: 3,
            minLines: 1,
            decoration: InputDecoration(labelText: l.notesNoNames),
          ),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(), child: Text(l.cancel)),
        FilledButton(
          key: const Key('worker-save'),
          onPressed: _name.text.trim().isEmpty ? null : () => Navigator.of(context).pop(_body()),
          child: Text(l.save),
        ),
      ],
    );
  }
}
