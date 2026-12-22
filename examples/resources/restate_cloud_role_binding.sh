# Role bindings are imported by their composite identity. All five formats are accepted:
#
#   account/<account_id>/user/<user_id>
#   account/<account_id>/group/<group_id>
#   account/<account_id>/organization_members
#   organization/<organization_id>/user/<user_id>
#   organization/<organization_id>/group/<group_id>
#
# Creating a binding that already has roles fails with the exact import command rather than
# overwriting another administrator's binding.
terraform import restate_cloud_role_binding.user account/acc_1a2b3c/user/usr_1a2b3c
terraform import restate_cloud_role_binding.group account/acc_1a2b3c/group/grp_1a2b3c
terraform import restate_cloud_role_binding.organization_members account/acc_1a2b3c/organization_members
terraform import restate_cloud_role_binding.organization_wide organization/org_1a2b3c/user/usr_1a2b3c
terraform import restate_cloud_role_binding.organization_owner organization/org_1a2b3c/group/grp_1a2b3c
