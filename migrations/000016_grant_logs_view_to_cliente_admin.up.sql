-- ============================================================================
-- Migration 000016: dar perm_logs_view al rol cliente_admin
-- ============================================================================
-- Los logs los ven los administradores: los de MRG (super_admin, admin y
-- platform_admin ya lo tienen) y también los de cada tenant cliente, siempre
-- limitados a su propio tenant. Los operarios siguen sin acceso.
--
-- Solo lectura: perm_logs_export y perm_logs_admin quedan reservados.
-- ============================================================================

UPDATE roles
SET permissions = permissions || '["perm_logs_view"]'::jsonb,
    updated_at  = NOW()
WHERE id = 'cliente_admin'
  AND NOT (permissions @> '["perm_logs_view"]'::jsonb);
