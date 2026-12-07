import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/record_form.dart';

/// Field specs of the records entities (backend internal/records/spec.go) for [showRecordForm].
class RecordSpecs {
  RecordSpecs(this.ref, this.l, this.lang);
  final WidgetRef ref;
  final AppLocalizations l;
  final String lang;

  EntityApi get _api => ref.read(entityApiProvider);

  FieldSpec get _notes => FieldSpec('notes', l.notesLabel, FieldKind.multiline);

  static const ecologyKinds = ['pollinator', 'beehive', 'beneficial', 'wildlife', 'tree_planting', 'habitat', 'conservation'];
  static const findingSeverities = ['observation', 'minor', 'major', 'critical'];

  String ecologyLabel(String k) => switch (k) {
    'pollinator' => l.ecoPollinator,
    'beehive' => l.ecoBeehive,
    'beneficial' => l.ecoBeneficial,
    'wildlife' => l.ecoWildlife,
    'tree_planting' => l.ecoTreePlanting,
    'habitat' => l.ecoHabitat,
    _ => l.ecoConservation,
  };

  String findingLabel(String k) => switch (k) {
    'observation' => l.findObservation,
    'minor' => l.findMinor,
    'major' => l.findMajor,
    _ => l.findCritical,
  };

  List<FieldSpec> document() => [
    FieldSpec('title', l.titleLabel, FieldKind.text, required: true),
    FieldSpec('type', l.documentType, FieldKind.choice, required: true, load: () => _api.lookups('document_type', lang)),
    FieldSpec('issued_on', l.issuedOn, FieldKind.date),
    FieldSpec('expires_on', l.expiresLabel, FieldKind.date, helper: l.expiryReminderHelp),
    FieldSpec('notes', l.notesLabel, FieldKind.multiline),
  ];

  List<FieldSpec> certification() => [
    FieldSpec('type', l.certType, FieldKind.choice, required: true, load: () => _api.lookups('cert_type', lang)),
    FieldSpec('body', l.certBody, FieldKind.text),
    FieldSpec('number', l.certNumber, FieldKind.text),
    FieldSpec('valid_from', l.validFrom, FieldKind.date),
    FieldSpec('valid_to', l.validTo, FieldKind.date),
    FieldSpec('scope', l.certScope, FieldKind.multiline),
    FieldSpec(
      'document_id',
      l.document,
      FieldKind.ref,
      load: () => _api.options('/v1/documents', (x) => x['title'] as String? ?? ''),
    ),
    _notes,
  ];

  List<FieldSpec> inspection() => [
    FieldSpec('date', l.date, FieldKind.date, required: true),
    FieldSpec(
      'certification_id',
      l.certification,
      FieldKind.ref,
      load: () => _api.options(
        '/v1/certifications',
        (x) => [x['body'], x['number']].where((s) => s != null && '$s'.isNotEmpty).join(' · '),
      ),
    ),
    FieldSpec('authority', l.authority, FieldKind.text),
    FieldSpec('findings', l.findingsSummary, FieldKind.multiline),
    FieldSpec(
      'corrective_ids',
      l.correctiveTasks,
      FieldKind.refs,
      load: () => _api.options('/v1/activities?sort=-updated_at', (x) => x['title'] as String? ?? ''),
    ),
    FieldSpec('closed', l.closedLabel, FieldKind.toggle),
    _notes,
  ];

  static const knowledgeKinds = ['sop', 'protocol', 'manual', 'training', 'lesson'];

  String knowledgeLabel(String k) => switch (k) {
    'sop' => l.kSop,
    'protocol' => l.kProtocol,
    'manual' => l.kManual,
    'training' => l.kTraining,
    _ => l.kLesson,
  };

  /// SOP / protocol / manual / lesson with its linked documents (`doc_ids`).
  List<FieldSpec> knowledge() => [
    FieldSpec('kind', l.kSop, FieldKind.choice, required: true, options: [
      for (final k in knowledgeKinds) (k, knowledgeLabel(k)),
    ]),
    FieldSpec('title', l.titleLabel, FieldKind.text, required: true),
    FieldSpec('body', l.steps, FieldKind.multiline),
    FieldSpec('revision', l.revisionLabel, FieldKind.text),
    FieldSpec(
      'doc_ids',
      l.linkedDocuments,
      FieldKind.refs,
      load: () => _api.options('/v1/documents', (x) => x['title'] as String? ?? ''),
    ),
    _notes,
  ];

  List<FieldSpec> finding() => [
    FieldSpec('description', l.description, FieldKind.multiline, required: true),
    FieldSpec('clause', l.clause, FieldKind.text),
    FieldSpec('severity', l.severity, FieldKind.choice, options: [for (final k in findingSeverities) (k, findingLabel(k))]),
    FieldSpec('due_date', l.dueDate, FieldKind.date),
    FieldSpec(
      'corrective_id',
      l.correctiveTask,
      FieldKind.ref,
      load: () => _api.options('/v1/activities?filter[status]=todo', (x) => x['title'] as String? ?? ''),
    ),
    FieldSpec('closed', l.closedLabel, FieldKind.toggle),
  ];

  List<FieldSpec> risk() => [
    FieldSpec('description', l.description, FieldKind.multiline, required: true),
    FieldSpec('probability', l.probability15, FieldKind.integer, min: 1, max: 5),
    FieldSpec('impact', l.impact15, FieldKind.integer, min: 1, max: 5),
    FieldSpec('mitigation', l.mitigation, FieldKind.multiline),
    FieldSpec('owner_id', l.riskOwner, FieldKind.ref, load: _api.members),
    FieldSpec('review_on', l.reviewOn, FieldKind.date),
    FieldSpec(
      'asset_id',
      l.machine,
      FieldKind.ref,
      load: () => _api.options('/v1/assets', (x) => x['name'] as String? ?? ''),
    ),
    _notes,
  ];

  List<FieldSpec> ecology() => [
    FieldSpec('kind', l.ecologyKind, FieldKind.choice, required: true, options: [
      for (final k in ecologyKinds) (k, ecologyLabel(k)),
    ]),
    FieldSpec(
      'subject_id',
      l.ecologySubject,
      FieldKind.ref,
      load: () => _api.options(
        '/v1/catalog?filter[kind][in]=pollinator,pest&sort=name&limit=100',
        (x) => x['name'] as String? ?? '',
      ),
    ),
    FieldSpec('date', l.date, FieldKind.date, required: true),
    FieldSpec('count', l.countLabel, FieldKind.integer, min: 0),
    FieldSpec(
      'farm_id',
      l.farm,
      FieldKind.ref,
      load: () => _api.options('/v1/farms', (x) => x['name'] as String? ?? ''),
    ),
    _notes,
  ];

  List<FieldSpec> training() => [
    FieldSpec(
      'person_id',
      l.person,
      FieldKind.ref,
      required: true,
      load: () => _api.options('/v1/people', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec(
      'knowledge_id',
      l.trainingTopic,
      FieldKind.ref,
      required: true,
      load: () => _api.options('/v1/knowledge', (x) => x['title'] as String? ?? ''),
    ),
    FieldSpec('date', l.date, FieldKind.date, required: true),
    FieldSpec('trainer', l.trainer, FieldKind.text),
    _notes,
  ];

  List<FieldSpec> coverPlan() => [
    FieldSpec('user_id', l.person, FieldKind.ref, load: _api.members, createOnly: true, helper: l.coverPlanWhoHelp),
    FieldSpec(
      'role_id',
      l.role,
      FieldKind.ref,
      createOnly: true,
      load: () => _api.options('/v1/org/roles', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec('backups', l.backups, FieldKind.refs, load: _api.members, helper: l.backupsHelp),
    FieldSpec('duties', l.duties, FieldKind.multiline),
    FieldSpec('handover_notes', l.handoverNotes, FieldKind.multiline),
    _notes,
  ];
}
