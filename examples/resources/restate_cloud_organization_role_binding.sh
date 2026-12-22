# Organization role bindings are imported by their composite identity. Both formats are accepted:
#
#   <organization_id>/user/<user_id>
#   <organization_id>/group/<group_id>
#
# Creating a binding that already has roles fails with the exact import command rather than
# overwriting another administrator's binding.
terraform import restate_cloud_organization_role_binding.engineering org_1a2b3c/group/grp_1a2b3c
terraform import restate_cloud_organization_role_binding.owner org_1a2b3c/user/usr_1a2b3c
