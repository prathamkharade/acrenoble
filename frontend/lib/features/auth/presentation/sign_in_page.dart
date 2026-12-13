import 'package:flutter_form_builder/flutter_form_builder.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:form_builder_validators/form_builder_validators.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/config/env.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, showError;
import '../application/auth_controller.dart';

/// Username + password. There is no self sign-up: platform admins enrol farms and
/// owners create their members (APP.md Roles). Platform admins also enter a TOTP code.
class SignInPage extends ConsumerStatefulWidget {
  const SignInPage({super.key});

  @override
  ConsumerState<SignInPage> createState() => _SignInPageState();
}

class _SignInPageState extends ConsumerState<SignInPage> {
  final _form = GlobalKey<FormBuilderState>();
  bool _needTotp = false;
  bool _busy = false;

  Future<void> _submit() async {
    if (!(_form.currentState?.saveAndValidate() ?? false)) return;
    final v = _form.currentState!.value;
    setState(() => _busy = true);
    try {
      await ref
          .read(authControllerProvider.notifier)
          .signIn(v['username'] as String, v['password'] as String, totpCode: v['totp'] as String?);
    } on ApiException catch (e) {
      if (!mounted) return;
      if (e.code == 'totp_required') {
        setState(() => _needTotp = true);
      } else {
        showError(context, e.message);
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    return Scaffold(
      body: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(Tokens.lg),
          child: ContentWidth(
            child: AutofillGroup(
              child: FormBuilder(
                key: _form,
                child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                  const SizedBox(height: Tokens.xxl),
                  Align(
                    alignment: AlignmentDirectional.centerStart,
                    child: ClipRRect(
                      borderRadius: BorderRadius.circular(Tokens.md),
                      child: Image.asset('assets/brand/logo.png', key: const Key('brand-logo'), width: 72, height: 72, semanticLabel: Env.appName),
                    ),
                  ),
                  const SizedBox(height: Tokens.md),
                  Text(Env.appName, style: t.titleLarge?.copyWith(color: Theme.of(context).colorScheme.primary)),
                  const SizedBox(height: Tokens.sm),
                  Text(l.welcome, style: t.headlineMedium),
                  const SizedBox(height: Tokens.sm),
                  Text(l.signInSubtitle, style: t.bodyLarge),
                  const SizedBox(height: Tokens.xl),
                  FormBuilderTextField(
                    name: 'username',
                    autocorrect: false,
                    enableSuggestions: false,
                    autofillHints: const [AutofillHints.username],
                    textInputAction: TextInputAction.next,
                    decoration: InputDecoration(labelText: l.username, hintText: l.usernameHint),
                    validator: FormBuilderValidators.compose([
                      FormBuilderValidators.required(),
                      FormBuilderValidators.maxLength(60),
                    ]),
                  ),
                  const SizedBox(height: Tokens.md),
                  FormBuilderTextField(
                    name: 'password',
                    obscureText: true,
                    autofillHints: const [AutofillHints.password],
                    textInputAction: _needTotp ? TextInputAction.next : TextInputAction.done,
                    decoration: InputDecoration(labelText: l.password),
                    validator: FormBuilderValidators.required(),
                    onSubmitted: (_) => _needTotp ? null : _submit(),
                  ),
                  if (_needTotp) ...[
                    const SizedBox(height: Tokens.md),
                    FormBuilderTextField(
                      name: 'totp',
                      autofocus: true,
                      keyboardType: TextInputType.number,
                      autofillHints: const [AutofillHints.oneTimeCode],
                      maxLength: 6,
                      decoration: InputDecoration(labelText: l.totpCode, helperText: l.totpHint),
                      validator: FormBuilderValidators.compose([
                        FormBuilderValidators.required(),
                        FormBuilderValidators.match(RegExp(r'^\d{6}$')),
                      ]),
                      onSubmitted: (_) => _submit(),
                    ),
                  ],
                  const SizedBox(height: Tokens.lg),
                  FilledButton(
                    onPressed: _busy ? null : _submit,
                    child: _busy
                        ? const SizedBox.square(dimension: 22, child: CircularProgressIndicator(strokeWidth: 2.5))
                        : Text(l.signIn),
                  ),
                  const SizedBox(height: Tokens.md),
                  Text(l.forgotPasswordHelp, style: t.bodyMedium, textAlign: TextAlign.center),
                  const SizedBox(height: Tokens.lg),
                  Text(l.termsNotice, style: t.bodySmall, textAlign: TextAlign.center),
                ]),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
