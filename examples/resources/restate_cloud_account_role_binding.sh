# Account role bindings are imported by their composite identity. All three formats are accepted:
#
#   <account_id>/user/<user_id>
#   <account_id>/group/<group_id>
#   <account_id>/organization_members
#
# Creating a binding that already has roles fails with the exact import command rather than
# overwriting another administrator's binding.
terraform import restate_cloud_account_role_binding.user acc_1a2b3c/user/usr_1a2b3c
terraform import restate_cloud_account_role_binding.group acc_1a2b3c/group/grp_1a2b3c
terraform import restate_cloud_account_role_binding.organization_members acc_1a2b3c/organization_members
