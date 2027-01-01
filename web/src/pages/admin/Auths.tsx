import { useMutation } from "@tanstack/react-query";
import { useNavigate, useRouter } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { AdminFormCard, AdminPageHeader, CHECKBOX_GROUP, FieldGrid } from "@/components/AdminPage";
import { ConfirmButton } from "@/components/ConfirmButton";
import { CheckboxField, FormField } from "@/components/FormField";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  AUTH_SOURCE_TYPES,
  type AdminAuthSourceDetail,
  type AdminAuthSourceForm,
  LDAP_SECURITY_PROTOCOLS,
  SMTP_AUTH_TYPES,
  createAdminAuthSource,
  deleteAdminAuthSource,
  updateAdminAuthSource,
} from "@/lib/queries/admin";
import { formErrors } from "@/lib/queries/request";
import { useFocusFirstError } from "@/lib/use-focus-error";
import { cn } from "@/lib/utils";

const LDAP = 2;
const SMTP = 3;
const PAM = 4;
const DLDAP = 5;
const SAML = 7;

const TEXTAREA_CLASS =
  "block w-full rounded-md border border-(--color-input) bg-(--color-field) px-3 py-2 font-mono text-sm text-(--color-foreground) outline-none transition-colors focus-visible:border-(--color-ring) focus-visible:ring-1 focus-visible:ring-(--color-ring) disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-(--color-destructive)";

// FIELD_ORDER is the display order of the fields, so the first one the server
// rejects gets focus.
const FIELD_ORDER = [
  "type",
  "name",
  "securityProtocol",
  "host",
  "port",
  "bindDN",
  "bindPassword",
  "userBase",
  "userDN",
  "filter",
  "adminFilter",
  "attributeUsername",
  "attributeName",
  "attributeSurname",
  "attributeMail",
  "groupDN",
  "groupFilter",
  "groupMemberUID",
  "userUID",
  "smtpAuth",
  "smtpHost",
  "smtpPort",
  "allowedDomains",
  "pamServiceName",
  "idpMetadataURL",
  "serviceProviderIssuer",
  "loginAttribute",
  "usernameAttribute",
  "emailAttribute",
  "fullNameAttribute",
  "adminAttribute",
  "adminValue",
  "serviceProviderCertificate",
  "serviceProviderPrivateKey",
] as const;

const NEW_SOURCE: AdminAuthSourceForm = {
  type: LDAP,
  name: "",
  isActive: true,
  isDefault: true,
  bindPassword: "",
  serviceProviderPrivateKey: "",
  securityProtocol: 0,
  host: "",
  port: 0,
  bindDN: "",
  userBase: "",
  userDN: "",
  filter: "",
  adminFilter: "",
  attributeUsername: "",
  attributeName: "",
  attributeSurname: "",
  attributeMail: "",
  attributesInBind: false,
  groupEnabled: false,
  groupDN: "",
  groupFilter: "",
  groupMemberUID: "",
  userUID: "",
  smtpAuth: "PLAIN",
  smtpHost: "",
  smtpPort: 0,
  allowedDomains: "",
  tls: false,
  pamServiceName: "",
  idpMetadataURL: "",
  serviceProviderIssuer: "",
  serviceProviderCertificate: "",
  loginAttribute: "",
  usernameAttribute: "",
  emailAttribute: "",
  fullNameAttribute: "",
  adminAttribute: "",
  adminValue: "",
  skipVerify: false,
};

const LDAP_FIELDS = [
  "securityProtocol",
  "host",
  "port",
  "filter",
  "adminFilter",
  "attributeUsername",
  "attributeName",
  "attributeSurname",
  "attributeMail",
  "groupEnabled",
  "groupDN",
  "groupFilter",
  "groupMemberUID",
  "userUID",
] as const;

// TYPE_FIELDS lists the fields of each type of source, besides those every
// type has.
const TYPE_FIELDS: Partial<Record<number, readonly (keyof AdminAuthSourceForm)[]>> = {
  [LDAP]: [...LDAP_FIELDS, "bindDN", "bindPassword", "userBase", "attributesInBind"],
  [DLDAP]: [...LDAP_FIELDS, "userDN"],
  [SMTP]: ["smtpAuth", "smtpHost", "smtpPort", "allowedDomains", "tls"],
  [PAM]: ["pamServiceName"],
  [SAML]: [
    "idpMetadataURL",
    "serviceProviderIssuer",
    "serviceProviderCertificate",
    "serviceProviderPrivateKey",
    "loginAttribute",
    "usernameAttribute",
    "emailAttribute",
    "fullNameAttribute",
    "adminAttribute",
    "adminValue",
  ],
};

function usesTLS(form: AdminAuthSourceForm) {
  const isLDAP = form.type === LDAP || form.type === DLDAP;
  return form.type === SMTP || form.type === SAML || (isLDAP && form.securityProtocol > 0);
}

// fieldsOfType resets the fields that the form does not show for the type of
// the source, so that values typed for another type are not saved with it.
// The form keeps them, in case the type is switched back.
function fieldsOfType(form: AdminAuthSourceForm): AdminAuthSourceForm {
  const { type, name, isActive, isDefault } = form;
  const ofType = Object.fromEntries((TYPE_FIELDS[type] ?? []).map((key) => [key, form[key]]));
  const skipVerify = usesTLS(form) && form.skipVerify;
  return { ...NEW_SOURCE, ...(ofType as Partial<AdminAuthSourceForm>), type, name, isActive, isDefault, skipVerify };
}

type TextKey = {
  [K in keyof AdminAuthSourceForm]: AdminAuthSourceForm[K] extends string ? K : never;
}[keyof AdminAuthSourceForm];

// AuthSourceForm creates an authentication source, or changes one when
// `source` is given. The fields shown depend on the type of the source.
function AuthSourceForm({ source }: { source?: AdminAuthSourceDetail }) {
  const { t } = useTranslation();
  const router = useRouter();
  const navigate = useNavigate();
  const [form, setForm] = useState<AdminAuthSourceForm>(() => {
    if (!source) return NEW_SOURCE;
    // Copy only the form fields, so read-only details such as the ID stay out
    // of update requests.
    const fields = Object.keys(NEW_SOURCE).map((key) => [key, source[key as keyof AdminAuthSourceDetail]]);
    return {
      ...(Object.fromEntries(fields) as AdminAuthSourceForm),
      bindPassword: "",
      serviceProviderPrivateKey: "",
    };
  });
  const save = useMutation({
    mutationFn: async () => {
      if (!source) return createAdminAuthSource(fieldsOfType(form));
      await updateAdminAuthSource(source.id, fieldsOfType(form));
      return undefined;
    },
    onSuccess: async (created) => {
      if (created) {
        toast.success(t("admin.auths.new_success", { name: created.name }));
        await navigate({ to: "/admin/auths" });
        return;
      }
      toast.success(t("admin.auths.update_success"));
      setForm({ ...form, bindPassword: "", serviceProviderPrivateKey: "" });
      await router.invalidate();
    },
  });
  useFocusFirstError(save.error, FIELD_ORDER);
  const { fields, formError } = formErrors(save.error);

  const isLDAP = form.type === LDAP || form.type === DLDAP;

  const textField = (key: TextKey, label: string, opts: { helper?: string; placeholder?: string } = {}) => (
    <FormField id={key} label={label} helper={opts.helper} error={fields[key]} invalid={key in fields}>
      <Input
        id={key}
        name={key}
        autoComplete="off"
        placeholder={opts.placeholder}
        value={form[key]}
        onChange={(e) => setForm({ ...form, [key]: e.target.value })}
      />
    </FormField>
  );
  const textareaField = (key: TextKey, label: string, opts: { helper?: string; placeholder?: string } = {}) => (
    <FormField id={key} label={label} helper={opts.helper} error={fields[key]} invalid={key in fields}>
      <textarea
        id={key}
        name={key}
        rows={4}
        spellCheck={false}
        placeholder={opts.placeholder}
        className={TEXTAREA_CLASS}
        value={form[key]}
        onChange={(e) => setForm({ ...form, [key]: e.target.value })}
      />
    </FormField>
  );
  const portField = (key: "port" | "smtpPort", label: string, placeholder: string) => (
    <FormField id={key} label={label} error={fields[key]} invalid={key in fields}>
      <Input
        id={key}
        name={key}
        type="number"
        inputMode="numeric"
        min={1}
        max={65535}
        className="max-w-40"
        placeholder={placeholder}
        value={form[key] || ""}
        onChange={(e) => setForm({ ...form, [key]: Number(e.target.value) })}
      />
    </FormField>
  );
  const flag = (key: "attributesInBind" | "groupEnabled" | "tls" | "skipVerify" | "isActive" | "isDefault") => ({
    id: key,
    checked: form[key],
    onChange: (checked: boolean) => setForm({ ...form, [key]: checked }),
  });

  return (
    <AdminFormCard
      pending={save.isPending}
      error={formError}
      onSubmit={() => save.mutate()}
      actions={
        <>
          <Button type="submit">
            {source
              ? save.isPending
                ? t("admin.auths.update_submitting")
                : t("admin.auths.update")
              : save.isPending
                ? t("admin.auths.new_submitting")
                : t("admin.auths.new")}
          </Button>
          {source && !source.fromFile ? (
            <ConfirmButton
              label={t("admin.auths.delete")}
              title={t("admin.auths.delete_auth_title")}
              description={t("admin.auths.delete_auth_desc")}
              action={() => deleteAdminAuthSource(source.id)}
              onDone={async () => {
                toast.success(t("admin.auths.deletion_success"));
                await navigate({ to: "/admin/auths" });
              }}
            />
          ) : null}
        </>
      }
    >
      <FieldGrid>
        {source ? (
          <div className="flex flex-col gap-1.5 text-sm">
            <span className="font-medium">{t("admin.auths.auth_type")}</span>
            <span className="flex min-h-10 items-center text-(--color-muted-foreground)">{source.typeName}</span>
          </div>
        ) : (
          <FormField id="type" label={t("admin.auths.auth_type")} error={fields.type} invalid={"type" in fields}>
            {/* Skipping the verification of a certificate is chosen for one
                type of source, so it does not follow to another, unlike the
                other fields that types share. */}
            <Select
              value={String(form.type)}
              onValueChange={(v) => setForm({ ...form, type: Number(v), skipVerify: false })}
            >
              <SelectTrigger id="type">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {AUTH_SOURCE_TYPES.map((s) => (
                  <SelectItem key={s.type} value={String(s.type)}>
                    {s.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </FormField>
        )}
        {textField("name", t("admin.auths.auth_name"))}

        {isLDAP ? (
          <>
            <FormField
              id="securityProtocol"
              label={t("admin.auths.security_protocol")}
              error={fields.securityProtocol}
              invalid={"securityProtocol" in fields}
            >
              <Select
                value={String(form.securityProtocol)}
                onValueChange={(v) => setForm({ ...form, securityProtocol: Number(v) })}
              >
                <SelectTrigger id="securityProtocol">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {LDAP_SECURITY_PROTOCOLS.map((p) => (
                    <SelectItem key={p.value} value={String(p.value)}>
                      {p.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormField>
            {textField("host", t("admin.auths.host"), { placeholder: "mydomain.com" })}
            {portField("port", t("admin.auths.port"), "636")}
            {form.type === LDAP ? (
              <>
                {textField("bindDN", t("admin.auths.bind_dn"), {
                  helper: t("admin.auths.bind_dn_helper"),
                  placeholder: "cn=Search,dc=mydomain,dc=com",
                })}
                <FormField
                  id="bindPassword"
                  label={t("admin.auths.bind_password")}
                  helper={
                    source?.hasBindPassword
                      ? `${t("admin.users.password_helper")} ${t("admin.auths.bind_password_helper")}`
                      : t("admin.auths.bind_password_helper")
                  }
                  error={fields.bindPassword}
                  invalid={"bindPassword" in fields}
                >
                  <Input
                    id="bindPassword"
                    name="bindPassword"
                    type="password"
                    autoComplete="new-password"
                    value={form.bindPassword}
                    onChange={(e) => setForm({ ...form, bindPassword: e.target.value })}
                  />
                </FormField>
                {textField("userBase", t("admin.auths.user_base"), { placeholder: "ou=Users,dc=mydomain,dc=com" })}
              </>
            ) : (
              textField("userDN", t("admin.auths.user_dn"), { placeholder: "uid=%s,ou=Users,dc=mydomain,dc=com" })
            )}
            {textField("filter", t("admin.auths.filter"), { placeholder: "(&(objectClass=posixAccount)(uid=%s))" })}
            {textField("adminFilter", t("admin.auths.admin_filter"))}
            {textField("attributeUsername", t("admin.auths.attribute_username"), {
              helper: t("admin.auths.attribute_username_placeholder"),
            })}
            {textField("attributeName", t("admin.auths.attribute_name"))}
            {textField("attributeSurname", t("admin.auths.attribute_surname"))}
            {textField("attributeMail", t("admin.auths.attribute_mail"), { placeholder: "mail" })}
          </>
        ) : null}

        {form.type === SMTP ? (
          <>
            <FormField
              id="smtpAuth"
              label={t("admin.auths.smtp_auth")}
              error={fields.smtpAuth}
              invalid={"smtpAuth" in fields}
            >
              <Select value={form.smtpAuth} onValueChange={(v) => setForm({ ...form, smtpAuth: v })}>
                <SelectTrigger id="smtpAuth">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {SMTP_AUTH_TYPES.map((a) => (
                    <SelectItem key={a} value={a}>
                      {a}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormField>
            {textField("smtpHost", t("admin.auths.smtphost"), { placeholder: "smtp.mydomain.com" })}
            {portField("smtpPort", t("admin.auths.smtpport"), "587")}
            {textField("allowedDomains", t("admin.auths.allowed_domains"), {
              helper: t("admin.auths.allowed_domains_helper"),
            })}
          </>
        ) : null}

        {form.type === PAM
          ? textField("pamServiceName", t("admin.auths.pam_service_name"), { placeholder: "system-auth" })
          : null}

        {form.type === SAML ? (
          <>
            {textField("idpMetadataURL", t("admin.auths.saml_idp_metadata_url"), {
              helper: t("admin.auths.saml_idp_metadata_url_helper"),
              placeholder: "https://idp.example.com/saml/metadata",
            })}
            {textField("serviceProviderIssuer", t("admin.auths.saml_sp_issuer"), {
              helper: t("admin.auths.saml_sp_issuer_helper"),
            })}
            {source?.samlMetadataURL ? (
              <FormField id="samlMetadataURL" label={t("admin.auths.saml_sp_metadata_url")} invalid={false}>
                <Input id="samlMetadataURL" readOnly value={source.samlMetadataURL} />
              </FormField>
            ) : null}
            {source?.samlACSURL ? (
              <FormField id="samlACSURL" label={t("admin.auths.saml_sp_acs_url")} invalid={false}>
                <Input id="samlACSURL" readOnly value={source.samlACSURL} />
              </FormField>
            ) : null}
            {textField("loginAttribute", t("admin.auths.saml_login_attribute"), {
              helper: t("admin.auths.saml_login_attribute_helper"),
            })}
            {textField("usernameAttribute", t("admin.auths.attribute_username"), {
              helper: t("admin.auths.saml_username_attribute_helper"),
            })}
            {textField("emailAttribute", t("admin.auths.attribute_mail"), { placeholder: "email" })}
            {textField("fullNameAttribute", t("admin.auths.saml_full_name_attribute"), { placeholder: "displayName" })}
            {textField("adminAttribute", t("admin.auths.saml_admin_attribute"), {
              helper: t("admin.auths.saml_admin_attribute_helper"),
              placeholder: "groups",
            })}
            {textField("adminValue", t("admin.auths.saml_admin_value"), { placeholder: "gogs-admins" })}
            {textareaField("serviceProviderCertificate", t("admin.auths.saml_sp_certificate"), {
              helper: t("admin.auths.saml_sp_certificate_helper"),
              placeholder: "-----BEGIN CERTIFICATE-----",
            })}
            {textareaField("serviceProviderPrivateKey", t("admin.auths.saml_sp_private_key"), {
              helper: source?.hasServiceProviderPrivateKey
                ? `${t("admin.users.password_helper")} ${t("admin.auths.saml_sp_private_key_helper")}`
                : t("admin.auths.saml_sp_private_key_helper"),
              placeholder: "-----BEGIN PRIVATE KEY-----",
            })}
          </>
        ) : null}
      </FieldGrid>

      <div className={cn(CHECKBOX_GROUP, "border-t border-(--color-border) pt-5")}>
        {isLDAP ? <CheckboxField label={t("admin.auths.verify_group_membership")} {...flag("groupEnabled")} /> : null}
        {isLDAP && form.groupEnabled ? (
          <FieldGrid className="my-3 border-l-2 border-(--color-border) pl-4">
            {textField("groupDN", t("admin.auths.group_search_base_dn"), {
              placeholder: "ou=group,dc=mydomain,dc=com",
            })}
            {textField("groupFilter", t("admin.auths.group_filter"), {
              placeholder: "(|(cn=gogs_users)(cn=admins))",
            })}
            {textField("groupMemberUID", t("admin.auths.group_attribute_contain_user_list"), {
              placeholder: "memberUid",
            })}
            {textField("userUID", t("admin.auths.user_attribute_listed_in_group"), { placeholder: "uid" })}
          </FieldGrid>
        ) : null}
        {form.type === LDAP ? (
          <CheckboxField label={t("admin.auths.attributes_in_bind")} {...flag("attributesInBind")} />
        ) : null}
        {form.type === SMTP ? <CheckboxField label={t("admin.auths.enable_tls")} {...flag("tls")} /> : null}
        {usesTLS(form) ? <CheckboxField label={t("admin.auths.skip_tls_verify")} {...flag("skipVerify")} /> : null}
        <CheckboxField label={t("admin.auths.activated")} {...flag("isActive")} />
        <CheckboxField label={t("admin.auths.default_auth")} {...flag("isDefault")} />
      </div>
    </AdminFormCard>
  );
}

// AdminAuthSourceNew adds an authentication source.
export function AdminAuthSourceNew() {
  const { t } = useTranslation();
  return (
    <div className="grid gap-4">
      <AdminPageHeader
        title={t("admin.auths.new")}
        back={{ to: "/admin/auths", label: t("admin.auths.auth_sources") }}
        crumb={t("admin.auths.new")}
      />
      <AuthSourceForm />
    </div>
  );
}

// AdminAuthSourceEdit changes or deletes an authentication source.
export function AdminAuthSourceEdit({ source }: { source: AdminAuthSourceDetail }) {
  const { t } = useTranslation();
  return (
    <div className="grid gap-4">
      <AdminPageHeader
        title={t("admin.auths.edit")}
        back={{ to: "/admin/auths", label: t("admin.auths.auth_sources") }}
        crumb={source.name}
      />
      <AuthSourceForm source={source} />
    </div>
  );
}
